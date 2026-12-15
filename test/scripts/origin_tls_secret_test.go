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

func TestHTTPSSecretCancellationStopsProcessTreeBeforeCleanup(t *testing.T) {
	valid, _, _ := certificatePFXFixtures(t)
	for _, tt := range []struct {
		signal, status, stubborn string
	}{
		{"TERM", "143", "false"},
		{"INT", "130", "false"},
		{"TERM", "143", "true"},
	} {
		t.Run(tt.signal+"/stubborn="+tt.stubborn, func(t *testing.T) {
			afdTestEnvironment(t)
			dir := t.TempDir()
			staging, source := filepath.Join(dir, "staging"), filepath.Join(dir, "source")
			if err := os.Mkdir(staging, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, []byte(valid), 0o600); err != nil {
				t.Fatal(err)
			}
			for key, value := range map[string]string{
				"ENABLE_AZURE_FRONT_DOOR": enabled, "ENABLE_AFD_PRIVATE_HTTPS_PROOF": enabled,
				"ORIGIN_AKV_NAME": "unit-vault", "ORIGIN_AKV_CERT_NAME": "unit-certificate",
				"ORIGIN_AKV_CERT_VERSION": "0123456789abcdef0123456789abcdef",
				"AGENT_TEMPDIRECTORY":     staging, "LOG_DIR": filepath.Join(dir, "logs"),
				"TLS_TEST_SOURCE": source, "TLS_TEST_STATE": dir,
				"TLS_TEST_SIGNAL": tt.signal, "TLS_TEST_STATUS": tt.status, "TLS_TEST_STUBBORN": tt.stubborn,
			} {
				t.Setenv(key, value)
			}
			writeAFDCommand(t, filepath.Join(dir, "az"), "#!/bin/bash\ncat \"$TLS_TEST_SOURCE\"\n")
			writeAFDCommand(t, filepath.Join(dir, "make"), `#!/bin/bash
set -euo pipefail
printf '%s\n' "$$" >"$TLS_TEST_STATE/make.pid"
child=
stop() { wait "$child"; exit 0; }
if [[ "$TLS_TEST_STUBBORN" == true ]]; then
  trap '' INT TERM
else
  trap stop INT TERM
fi
env --default-signal=INT,TERM bash -c '
set -euo pipefail
stop() {
  [[ -f "$ORIGIN_KEY_FILE" ]]
  sleep 0.2
  [[ -f "$ORIGIN_KEY_FILE" ]]
  printf "%s\n" "$1" >"$TLS_TEST_STATE/child.stopped"
  exit 0
}
trap "stop INT" INT
trap "stop TERM" TERM
touch "$TLS_TEST_STATE/child.ready"
while :; do sleep 0.04; done
' &
child=$!
printf '%s\n' "$child" >"$TLS_TEST_STATE/child.pid"
wait "$child"
while :; do sleep 0.04; done
`)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "-c", `
set -euo pipefail
wrapper=
cleanup_fixture() {
  for name in child make; do
    if [[ -f "$TLS_TEST_STATE/$name.pid" ]]; then
      kill -KILL -- "$(cat "$TLS_TEST_STATE/$name.pid")" 2>/dev/null || true
    fi
  done
  if [[ -n "$wrapper" ]]; then
    kill -KILL -- "$wrapper" 2>/dev/null || true
    wait "$wrapper" 2>/dev/null || true
  fi
}
trap cleanup_fixture EXIT
set -m
bash ./origin-tls-e2e.sh &
wrapper=$!
set +m
for ((i=0; i<100; i++)); do
  [[ ! -f "$TLS_TEST_STATE/child.ready" || ! -f "$TLS_TEST_STATE/child.pid" ]] || break
  sleep 0.04
done
[[ -f "$TLS_TEST_STATE/child.ready" && -f "$TLS_TEST_STATE/child.pid" ]]
kill -s "$TLS_TEST_SIGNAL" -- "$wrapper"
for ((i=0; i<200; i++)); do
  kill -0 "$wrapper" 2>/dev/null || break
  sleep 0.04
done
if kill -0 "$wrapper" 2>/dev/null; then
  echo "wrapper did not stop its running test tree within the cancellation deadline" >&2
  exit 1
fi
status=0
wait "$wrapper" || status=$?
[[ "$status" == "$TLS_TEST_STATUS" ]]
[[ "$(cat "$TLS_TEST_STATE/child.stopped")" == "$TLS_TEST_SIGNAL" ]]
for name in child make; do
  state="$(ps -o stat= -p "$(cat "$TLS_TEST_STATE/$name.pid")")" || state=
  [[ -z "$state" || "$state" == *Z* ]]
done
`)
			if err != nil {
				t.Fatalf("cancellation did not stop tests before cleanup: %v %s", err, output)
			}
			entries, err := os.ReadDir(staging)
			if err != nil || len(entries) != 0 {
				t.Fatalf("temporary certificate files survived cancellation: %v", err)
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
