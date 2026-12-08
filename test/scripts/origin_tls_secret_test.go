/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package scripts

import (
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTTPSSecretDownloadAndCleanup(t *testing.T) {
	valid, publicOnly, caFirst := certificatePFXFixtures(t)
	for _, tt := range []struct {
		name, source, version, readExit, testExit string
		fails, runsTests                          bool
	}{
		{"valid", valid, "0123456789abcdef0123456789abcdef", "0", "0", false, true},
		{"CA-first certificate bags", caFirst, "0123456789abcdef0123456789abcdef", "0", "0", false, true},
		{"test failure", valid, "0123456789abcdef0123456789abcdef", "0", "29", true, true},
		{"termination", valid, "0123456789abcdef0123456789abcdef", "0", "143", true, true},
		{"denied read", "", "0123456789abcdef0123456789abcdef", "37", "0", true, false},
		{"failed read with data", valid, "0123456789abcdef0123456789abcdef", "37", "0", true, false},
		{"bad encoding", "%%%invalid", "0123456789abcdef0123456789abcdef", "0", "0", true, false},
		{"bad PFX", base64.StdEncoding.EncodeToString([]byte("invalid PFX")), "0123456789abcdef0123456789abcdef", "0", "0", true, false},
		{"public only", publicOnly, "0123456789abcdef0123456789abcdef", "0", "0", true, false},
		{"unpinned", valid, "", "0", "0", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			dir := t.TempDir()
			source, calls := filepath.Join(dir, "source"), filepath.Join(dir, "calls")
			staging := filepath.Join(dir, "staging")
			if err := os.Mkdir(staging, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, []byte(tt.source), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", enabled)
			t.Setenv("ORIGIN_AKV_NAME", "unit-vault")
			t.Setenv("ORIGIN_AKV_CERT_NAME", "unit-certificate")
			t.Setenv("ORIGIN_AKV_CERT_VERSION", tt.version)
			t.Setenv("ORIGIN_TLS_HOSTNAME", "service.example.invalid")
			t.Setenv("AGENT_TEMPDIRECTORY", staging)
			t.Setenv("LOG_DIR", filepath.Join(dir, "logs"))
			t.Setenv("TLS_TEST_SOURCE", source)
			t.Setenv("TLS_TEST_CALLS", calls)
			t.Setenv("TLS_TEST_READ_EXIT", tt.readExit)
			t.Setenv("TLS_TEST_EXIT", tt.testExit)
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
[[ "$*" == "keyvault secret show --vault-name unit-vault --name unit-certificate --version 0123456789abcdef0123456789abcdef --query value -o tsv --only-show-errors" ]]
cat "$TLS_TEST_SOURCE"
exit "$TLS_TEST_READ_EXIT"
`)
			writeAFDCommand(t, filepath.Join(dir, "make"), `#!/bin/bash
set -euo pipefail
[[ "$*" == e2e-tests ]]
[[ "$(stat -c %a "$ORIGIN_KEY_FILE")" == 600 ]]
[[ "$(stat -c %a "$ORIGIN_CERT_CHAIN_FILE")" == 600 ]]
[[ "$(stat -c %a "$(dirname "$ORIGIN_KEY_FILE")")" == 700 ]]
openssl pkey -in "$ORIGIN_KEY_FILE" -check -noout >/dev/null
openssl x509 -in "$ORIGIN_CERT_CHAIN_FILE" -noout >/dev/null
cmp <(openssl x509 -in "$ORIGIN_CERT_CHAIN_FILE" -pubkey -noout | openssl pkey -pubin -outform DER) \
  <(openssl pkey -in "$ORIGIN_KEY_FILE" -pubout -outform DER)
[[ "$(grep -c 'BEGIN CERTIFICATE' "$ORIGIN_CERT_CHAIN_FILE")" == 2 ]]
openssl verify -CAfile "$ORIGIN_CERT_CHAIN_FILE" "$ORIGIN_CERT_CHAIN_FILE" >/dev/null
echo tests >>"$TLS_TEST_CALLS"
if [[ "$TLS_TEST_EXIT" == 143 ]]; then
  kill -TERM "$PPID"
  exit 0
fi
exit "$TLS_TEST_EXIT"
`)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "./origin-tls-e2e.sh")
			if (err != nil) != tt.fails {
				t.Fatalf("download/test status: %v %s", err, output)
			}
			if tt.runsTests && tt.fails {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || (exit.ExitCode() != 29 && exit.ExitCode() != 143) {
					t.Fatalf("test/signal failure status was lost: %v", err)
				}
			}
			_, callErr := os.Stat(calls)
			if (callErr == nil) != tt.runsTests {
				t.Fatalf("unexpected test invocation: %v %s", callErr, output)
			}
			entries, err := os.ReadDir(staging)
			if err != nil || len(entries) != 0 {
				t.Fatalf("temporary certificate files survived: %v", err)
			}
			if tt.runsTests {
				for _, expected := range []string{
					"Configured ORIGIN_TLS_HOSTNAME: service.example.invalid",
					"subject=", "issuer=", "notBefore=", "notAfter=", "Fingerprint=",
					"DNS:unit.invalid", "DNS:*.example.invalid",
				} {
					if !strings.Contains(output, expected) {
						t.Fatalf("missing public certificate diagnostic %q: %s", expected, output)
					}
				}
			}
			if strings.Contains(output, "PRIVATE KEY") || strings.Contains(output, "-----BEGIN ") ||
				(tt.source != "" && strings.Contains(output, tt.source)) {
				t.Fatal("download/test wrapper logged PEM or backing-secret contents")
			}
		})
	}
}

func TestHTTPSSecretDownloadRejectsArtifactOrCheckoutStaging(t *testing.T) {
	for _, scope := range []string{"checkout", "logs", "artifacts"} {
		t.Run(scope, func(t *testing.T) {
			afdTestEnvironment(t)
			dir := t.TempDir()
			staging := dir
			switch scope {
			case "checkout":
				inside, err := os.MkdirTemp(".", ".origin-tls-staging-test-")
				if err != nil {
					t.Fatal(err)
				}
				staging, err = filepath.Abs(inside)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Remove(staging); err != nil {
						t.Error(err)
					}
				})
			case "logs":
				t.Setenv("LOG_DIR", dir)
			case "artifacts":
				t.Setenv("BUILD_ARTIFACTSTAGINGDIRECTORY", dir)
			}
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", enabled)
			t.Setenv("ORIGIN_AKV_NAME", "unit-vault")
			t.Setenv("ORIGIN_AKV_CERT_NAME", "unit-certificate")
			t.Setenv("ORIGIN_AKV_CERT_VERSION", "0123456789abcdef0123456789abcdef")
			t.Setenv("AGENT_TEMPDIRECTORY", staging)
			writeAFDCommand(t, filepath.Join(dir, "az"), "#!/bin/bash\necho unexpected-secret-access\nexit 1\n")
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "./origin-tls-e2e.sh")
			if err == nil || !strings.Contains(output, "outside the checkout and artifacts") || strings.Contains(output, "unexpected-secret-access") {
				t.Fatalf("unsafe staging reached Key Vault: %v %s", err, output)
			}
			entries, err := filepath.Glob(filepath.Join(staging, "fleet-origin-tls.*"))
			if err != nil || len(entries) != 0 {
				t.Fatal("rejected staging directory was not removed")
			}
		})
	}
}
