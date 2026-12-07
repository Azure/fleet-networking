/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package scripts

import (
	"context"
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
	valid, publicOnly := certificatePFXFixtures(t)
	const version = "0123456789abcdef0123456789abcdef"
	for _, tt := range []struct {
		name, source, version, readExit string
		fails, reads                    bool
	}{
		{"valid private key", valid, version, "0", false, true},
		{"denied read", "", version, "37", true, true},
		{"upstream failure despite valid data", valid, version, "37", true, true},
		{"invalid encoding", "%%%invalid", version, "0", true, true},
		{"invalid PFX", base64.StdEncoding.EncodeToString([]byte("not PKCS12")), version, "0", true, true},
		{"certificate without private key", publicOnly, version, "0", true, true},
		{"unpinned version", valid, "", "0", true, false},
		{"malformed version", valid, "latest", "0", true, false},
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
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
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
			_, statErr := os.Stat(calls)
			if (statErr == nil) != tt.reads {
				t.Fatalf("unexpected Key Vault access: %v", statErr)
			}
			if strings.Contains(output, "PRIVATE KEY") || (tt.source != "" && strings.Contains(output, tt.source)) {
				t.Fatal("preflight logged private fixture material")
			}
		})
	}
}

func TestHTTPSCertificateFilesAreRemoved(t *testing.T) {
	var script string
	for _, step := range certificatePipelineSteps(t) {
		if step.DisplayName == "Run E2E tests" {
			script = step.Inputs.InlineScript
		}
	}
	if script == "" {
		t.Fatal("E2E test step not found")
	}
	valid, _ := certificatePFXFixtures(t)
	for _, mode := range []string{"success", "test-fails", "denied", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			afdTestEnvironment(t)
			dir := t.TempDir()
			source := filepath.Join(dir, "source")
			data := valid
			if mode == "invalid" {
				data = "invalid"
			}
			if err := os.WriteFile(source, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("AGENT_TEMPDIRECTORY", dir)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", "true")
			t.Setenv("ENABLE_TRAFFIC_MANAGER", "false")
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", "false")
			t.Setenv("ORIGIN_AKV_NAME", "unit-vault")
			t.Setenv("ORIGIN_AKV_CERT_NAME", "unit-cert")
			t.Setenv("ORIGIN_AKV_CERT_VERSION", "0123456789abcdef0123456789abcdef")
			t.Setenv("TLS_TEST_MODE", mode)
			t.Setenv("TLS_TEST_SOURCE", source)
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
[[ "$TLS_TEST_MODE" != denied ]] || exit 1
cat "$TLS_TEST_SOURCE"
`)
			writeAFDCommand(t, filepath.Join(dir, "make"), `#!/bin/bash
set -euo pipefail
[[ -s "$ORIGIN_CERT_CHAIN_FILE" && -s "$ORIGIN_KEY_FILE" ]]
[[ "$(stat -c %a "$ORIGIN_KEY_FILE")" == 600 ]]
[[ "$TLS_TEST_MODE" != test-fails ]]
`)
			output, err := runAFDScript(t, "-c", script)
			if (err != nil) != (mode != "success") {
				t.Fatalf("unexpected result: %v %s", err, output)
			}
			matches, err := filepath.Glob(filepath.Join(dir, "origin-tls.*"))
			if err != nil || len(matches) != 0 {
				t.Fatalf("temporary key files remain: %v %v", matches, err)
			}
			if strings.Contains(output, "PRIVATE KEY") || strings.Contains(output, valid) {
				t.Fatal("private key material appeared in output")
			}
		})
	}
}

func certificatePFXFixtures(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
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
		"-keyout", key, "-out", cert, "-days", "1", "-subj", "/CN=unit.invalid")
	valid := run("pkcs12", "-export", "-inkey", key, "-in", cert, "-passout", "pass:")
	publicOnly := run("pkcs12", "-export", "-nokeys", "-in", cert, "-passout", "pass:")
	return base64.StdEncoding.EncodeToString(valid), base64.StdEncoding.EncodeToString(publicOnly)
}
