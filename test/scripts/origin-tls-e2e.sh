#!/bin/bash
set +x
set -euo pipefail
umask 077

if [[ "${ENABLE_AZURE_FRONT_DOOR:-false}" != true || "${ENABLE_AFD_PRIVATE_HTTPS_PROOF:-false}" != true ]]; then
  echo "error: certificate download requires AFD with HTTPS proof enabled" >&2
  exit 1
fi
: "${ORIGIN_AKV_NAME:?Set the approved Key Vault name}"
: "${ORIGIN_AKV_CERT_NAME:?Set the certificate backing-secret name}"
if [[ ! "${ORIGIN_AKV_CERT_VERSION:-}" =~ ^[0-9a-fA-F]{32}$ ]]; then
  echo "error: HTTPS certificate download requires an exact 32-hex-digit backing-secret version" >&2
  exit 1
fi

directory="$(mktemp -d "${AGENT_TEMPDIRECTORY:-${TMPDIR:-/tmp}}/fleet-origin-tls.XXXXXXXX")"
cleanup() {
  rm -f -- "$directory/certificate.pfx" "$directory/tls.crt" "$directory/tls.key"
  rmdir -- "$directory"
}
test_pid=
launching_tests=false
pending_signal=
cancel_tests() {
  # A signal between the asynchronous launch and $! capture must not strand tests.
  if [[ "$launching_tests" == true && -z "$test_pid" ]]; then
    pending_signal="$1"
    return
  fi
  trap '' INT TERM
  set +m
  if [[ -n "$test_pid" ]]; then
    if ! kill -s "$1" -- "-$test_pid" 2>/dev/null && kill -0 -- "-$test_pid" 2>/dev/null; then
      echo "error: could not forward cancellation to the test process group" >&2
    fi
    for ((attempt=0; attempt<50; attempt++)); do
      kill -0 -- "-$test_pid" 2>/dev/null || break
      sleep 0.1
    done
    if kill -0 -- "-$test_pid" 2>/dev/null; then
      echo "Test process group did not stop within five seconds; forcing termination" >&2
      if ! kill -KILL -- "-$test_pid" 2>/dev/null && kill -0 -- "-$test_pid" 2>/dev/null; then
        echo "error: could not terminate the test process group" >&2
        exit 1
      fi
    fi
    local status=0
    wait "$test_pid" || status=$?
    printf 'Test process stopped after %s (status=%d)\n' "$1" "$status" >&2
  fi
  if [[ "$1" == INT ]]; then
    exit 130
  fi
  exit 143
}
trap cleanup EXIT
trap 'cancel_tests INT' INT
trap 'cancel_tests TERM' TERM
directory="$(cd -- "$directory" && pwd -P)"
repository="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd -P)"
for protected in "$repository" "${LOG_DIR:-}" "${BUILD_ARTIFACTSTAGINGDIRECTORY:-}"; do
  if [[ -n "$protected" && "$directory/" == "$(realpath -m -- "$protected")/"* ]]; then
    echo "error: temporary certificate files must be outside the checkout and artifacts" >&2
    exit 1
  fi
done

export ORIGIN_CERT_CHAIN_FILE="$directory/tls.crt"
export ORIGIN_KEY_FILE="$directory/tls.key"
az keyvault secret show --vault-name "$ORIGIN_AKV_NAME" \
  --name "$ORIGIN_AKV_CERT_NAME" --version "$ORIGIN_AKV_CERT_VERSION" \
  --query value -o tsv --only-show-errors |
  base64 --decode >"$directory/certificate.pfx"
# PKCS12 bag order need not put the key-associated leaf before the CA certificates.
openssl pkcs12 -in "$directory/certificate.pfx" -passin pass: -clcerts -nokeys -out "$ORIGIN_CERT_CHAIN_FILE"
openssl pkcs12 -in "$directory/certificate.pfx" -passin pass: -cacerts -nokeys >>"$ORIGIN_CERT_CHAIN_FILE"
openssl pkcs12 -in "$directory/certificate.pfx" -passin pass: -nocerts -nodes |
  openssl pkey -out "$ORIGIN_KEY_FILE"
openssl pkey -in "$ORIGIN_KEY_FILE" -check -noout >/dev/null
printf 'Origin TLS leaf certificate diagnostics (public metadata only)\nConfigured ORIGIN_TLS_HOSTNAME: %s\n' "${ORIGIN_TLS_HOSTNAME:-<unset>}"
openssl x509 -in "$ORIGIN_CERT_CHAIN_FILE" -noout -subject -issuer -dates -fingerprint -sha256 -ext subjectAltName
# Job control gives the test tree its own process group and default INT handling.
launching_tests=true
set -m
make e2e-tests &
test_pid=$!
set +m
launching_tests=false
if [[ -n "$pending_signal" ]]; then
  cancel_tests "$pending_signal"
fi
wait "$test_pid"
