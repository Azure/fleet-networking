#!/bin/bash
set +x
set -euo pipefail
umask 077

if [[ "${ENABLE_AZURE_FRONT_DOOR:-false}" != true || "${ENABLE_AFD_PRIVATE_HTTPS_PROOF:-false}" != true ]]; then
  echo "error: certificate download requires the explicit AFD HTTPS proof opt-in" >&2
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
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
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
make e2e-tests
