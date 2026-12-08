/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package scripts

import (
	"bytes"
	"context"
	"encoding/asn1"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

type certificatePipelineStep struct {
	Task, DisplayName, Condition string
	Bash                         string
	Inputs                       struct {
		InlineScript, AzureSubscription string
	}
}

func certificatePipelineSteps(t *testing.T) []certificatePipelineStep {
	t.Helper()
	var pipeline struct {
		Jobs []map[string][]struct {
			Steps []certificatePipelineStep
		}
	}
	data := readAFDFile(t, filepath.Join("..", "..", ".pipeline", "e2e-tests.yaml"))
	if err := yaml.Unmarshal([]byte(data), &pipeline); err != nil {
		t.Fatal(err)
	}
	for _, expansion := range pipeline.Jobs {
		for _, jobs := range expansion {
			for _, job := range jobs {
				return job.Steps
			}
		}
	}
	t.Fatal("E2E pipeline job not found")
	return nil
}

func TestAFDCertificatePreflightGatesSetupAndPreservesServiceConnection(t *testing.T) {
	steps := certificatePipelineSteps(t)
	preflight, setup := -1, -1
	for i, step := range steps {
		switch step.DisplayName {
		case "Check AFD backend private key access":
			preflight = i
		case "Set up E2E environment":
			setup = i
		}
	}
	if preflight < 0 || setup <= preflight {
		t.Fatal("certificate verification must precede environment setup")
	}
	check := steps[preflight]
	if check.Condition != "and(succeeded(), eq(variables['ENABLE_AZURE_FRONT_DOOR'], 'true'))" {
		t.Fatal("certificate access must be gated to successful AFD jobs only")
	}
	if check.Task != "AzureCLI@2" || check.Inputs.AzureSubscription != "${{ parameters.serviceConnection }}" ||
		check.Inputs.AzureSubscription != steps[setup].Inputs.AzureSubscription || steps[setup].Condition != "" {
		t.Fatal("preflight and setup must use the existing connection and fail-closed step ordering")
	}
}

func TestAFDCertificatePreflightStreamsExactVersionAndRejectsFailures(t *testing.T) {
	var script string
	for _, step := range certificatePipelineSteps(t) {
		if step.DisplayName == "Check AFD backend private key access" {
			script = step.Inputs.InlineScript
		}
	}
	if script == "" {
		t.Fatal("certificate preflight script not found")
	}
	valid, publicOnly, _ := certificatePFXFixtures(t)
	const version = "0123456789abcdef0123456789abcdef"
	for _, tt := range []struct {
		name, source, version, readExit, resolved string
		fails, reads                              bool
	}{
		{"valid private key", valid, version, "0", "", false, true},
		{"latest resolved once", valid, "latest", "0", version, false, true},
		{"latest lookup denied", valid, "latest", "0", "denied", true, false},
		{"latest missing ID", valid, "latest", "0", "", true, false},
		{"latest invalid version", valid, "latest", "0", "invalid", true, false},
		{"latest value denied", "", "latest", "37", version, true, true},
		{"denied read", "", version, "37", "", true, true},
		{"upstream failure despite valid data", valid, version, "37", "", true, true},
		{"invalid encoding", "%%%invalid", version, "0", "", true, true},
		{"invalid PFX", base64.StdEncoding.EncodeToString([]byte("not PKCS12")), version, "0", "", true, true},
		{"certificate without private key", publicOnly, version, "0", "", true, true},
		{"unpinned version", valid, "", "0", "", true, false},
		{"malformed version", valid, "invalid", "0", "", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			dir := t.TempDir()
			source, calls := filepath.Join(dir, "unit-fixture"), filepath.Join(dir, "calls")
			if err := os.WriteFile(source, []byte(tt.source), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ORIGIN_AKV_NAME", "unit-vault")
			t.Setenv("ORIGIN_AKV_CERT_NAME", "unit-certificate")
			t.Setenv("ORIGIN_AKV_CERT_VERSION", tt.version)
			t.Setenv("AFD_TEST_CERT_SOURCE", source)
			t.Setenv("AFD_TEST_CERT_CALLS", calls)
			t.Setenv("AFD_TEST_CERT_EXIT", tt.readExit)
			t.Setenv("AFD_TEST_CERT_RESOLVED", tt.resolved)
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
if [[ "$*" == "keyvault secret show --vault-name unit-vault --name unit-certificate --query id -o tsv --only-show-errors" ]]; then
  echo resolve >>"$AFD_TEST_CERT_CALLS"
  [[ "$AFD_TEST_CERT_RESOLVED" != denied ]] || exit 37
  if [[ -n "$AFD_TEST_CERT_RESOLVED" ]]; then
    printf 'https://unit-vault.vault.azure.net/secrets/unit-certificate/%s\n' "$AFD_TEST_CERT_RESOLVED"
  fi
  exit 0
fi
[[ "$*" == "keyvault secret show --vault-name unit-vault --name unit-certificate --version 0123456789abcdef0123456789abcdef --query value -o tsv --only-show-errors" ]]
echo read >>"$AFD_TEST_CERT_CALLS"
cat "$AFD_TEST_CERT_SOURCE"
exit "$AFD_TEST_CERT_EXIT"
`)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "-c", script)
			verified := strings.Contains(output, "AFD backend private key access verified.")
			if (err != nil) != tt.fails || verified == tt.fails {
				t.Fatalf("preflight success/failure mismatch: %v %s", err, output)
			}
			wantCalls := ""
			if tt.version == "latest" {
				wantCalls = "resolve\n"
			}
			if tt.reads {
				wantCalls += "read\n"
			}
			if wantCalls != "" && readAFDFile(t, calls) != wantCalls {
				t.Fatalf("unexpected Key Vault calls, want %q", wantCalls)
			}
			if wantCalls == "" {
				if _, err := os.Stat(calls); !os.IsNotExist(err) {
					t.Fatalf("invalid input reached Key Vault: %v", err)
				}
			}
			pinned := strings.Contains(output, "##vso[task.setvariable variable=ORIGIN_AKV_CERT_VERSION]"+version)
			if pinned == tt.fails {
				t.Fatalf("only successful validation may publish the exact version: %s", output)
			}
			if strings.Contains(output, "PRIVATE KEY") || (tt.source != "" && strings.Contains(output, tt.source)) {
				t.Fatal("preflight logged private fixture material")
			}
		})
	}
}

func certificatePFXFixtures(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
	caKey, caCert, csr := filepath.Join(dir, "ca.key"), filepath.Join(dir, "ca.pem"), filepath.Join(dir, "cert.csr")
	run := func(args ...string) []byte {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		data, err := exec.CommandContext(ctx, "openssl", args...).Output()
		if err != nil {
			t.Fatalf("create disposable unit-test certificate fixture: %v", err)
		}
		return data
	}
	run("req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes",
		"-keyout", caKey, "-out", caCert, "-days", "1", "-subj", "/CN=Disposable unit CA")
	run("req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes",
		"-keyout", key, "-out", csr, "-subj", "/CN=unit.invalid")
	extensions := filepath.Join(dir, "extensions.cnf")
	if err := os.WriteFile(extensions, []byte("subjectAltName=DNS:unit.invalid,DNS:*.example.invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("x509", "-req", "-in", csr, "-CA", caCert, "-CAkey", caKey, "-set_serial", "1",
		"-out", cert, "-days", "1", "-extfile", extensions)
	valid := run("pkcs12", "-export", "-inkey", key, "-in", cert, "-certfile", caCert, "-passout", "pass:")
	publicOnly := run("pkcs12", "-export", "-nokeys", "-in", cert, "-certfile", caCert, "-passout", "pass:")
	// Only this disposable fixture omits encryption/MAC so certificate bags can be reordered without changing their attributes.
	unordered := run("pkcs12", "-export", "-inkey", key, "-in", cert, "-certfile", caCert,
		"-passout", "pass:", "-keypbe", "NONE", "-certpbe", "NONE", "-nomac")
	caFirst := caFirstCertificatePFX(t, unordered)
	return base64.StdEncoding.EncodeToString(valid), base64.StdEncoding.EncodeToString(publicOnly),
		base64.StdEncoding.EncodeToString(caFirst)
}

func caFirstCertificatePFX(t *testing.T, data []byte) []byte {
	t.Helper()
	decode := func(data []byte, target interface{}) {
		t.Helper()
		if rest, err := asn1.Unmarshal(data, target); err != nil || len(rest) != 0 {
			t.Fatalf("decode disposable PKCS12 fixture: %v", err)
		}
	}
	type contentInfo struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue `asn1:"explicit,optional,tag:0"`
	}
	var pfx struct {
		Version  int
		AuthSafe contentInfo
	}
	decode(data, &pfx)
	var authenticatedSafe []byte
	decode(pfx.AuthSafe.Content.Bytes, &authenticatedSafe)
	var contents []contentInfo
	decode(authenticatedSafe, &contents)
	for _, content := range contents {
		var safe []byte
		decode(content.Content.Bytes, &safe)
		var bags []asn1.RawValue
		decode(safe, &bags)
		certificates := make([]int, 0, len(bags))
		for i, bag := range bags {
			var fields []asn1.RawValue
			decode(bag.FullBytes, &fields)
			if len(fields) == 0 {
				t.Fatal("empty PKCS12 bag")
			}
			var id asn1.ObjectIdentifier
			decode(fields[0].FullBytes, &id)
			if id.Equal(asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 3}) {
				certificates = append(certificates, i)
			}
		}
		if len(certificates) != 2 {
			continue
		}
		first, last := certificates[0], certificates[1]
		bags[first], bags[last] = bags[last], bags[first]
		reordered, err := asn1.Marshal(bags)
		if err != nil {
			t.Fatal(err)
		}
		if len(reordered) != len(safe) || bytes.Count(data, safe) != 1 {
			t.Fatal("cannot replace the certificate bags without changing PKCS12 container lengths")
		}
		return bytes.Replace(data, safe, reordered, 1)
	}
	t.Fatal("PKCS12 fixture must contain leaf and CA certificate bags")
	return nil
}
