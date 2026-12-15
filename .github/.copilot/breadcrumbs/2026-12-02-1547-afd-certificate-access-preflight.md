# AFD certificate-access preflight

## Requirements and authorization

- Incorporate the streaming certificate/private-key access check from
  `ci/e2e-afd-cert-access` and build 194197150.
- User approved AFD jobs only, not a new Key Vault dependency for other scenarios.
- Verify the exact supplied backing-secret version before use.
- Local read-only verification failed with a wrong-tenant token issuer; there
  was no cached account in the vault's primary tenant. No secret value was read.
- User approved: "Implement exact-version CI verification before setup".
  Do not start a live pipeline, change login state, grant permissions or create
  Azure resources during this implementation.
- Preserve merged #460 resource-group/run ownership boundaries. It is already
  an ancestor of this branch. Existing AKV access is an external prerequisite,
  not permission implied by Contributor on the E2E resource group.

## Plan and success criteria

1. [x] Add configurable vault/secret/exact-version identifiers to Azure Pipelines
   and an AFD-only fail-closed streaming preflight before E2E setup.
2. [x] Add offline regressions for successful key verification, read/decoder/
   PFX/key failures and upstream failure despite successful downstream parsing.
   Verify AFD-only gating and setup ordering without contacting Azure.
3. [x] Update E2E/CSI documentation; run affected tests, vet, lint, Bash/YAML
   checks and diff hygiene. Report that exact-version live verification is
   deferred to the authorized CI service connection.

## Decisions and boundaries

- Reuse `ORIGIN_AKV_NAME`, `ORIGIN_AKV_CERT_NAME` and
  `ORIGIN_AKV_CERT_VERSION`. Pipeline parameters supply their values; CI pins
  the provided immutable version rather than trusting whichever version is latest.
- `az keyvault secret show` -> Base64 decode -> PKCS12 private-key extraction ->
  `openssl pkey -noout -check`; no private contents are printed or saved.
  Keep pipefail and disable shell tracing.
- This deliberately permits a streaming private-key preflight on the CI agent,
  separate from the Go E2E runner's CSI-only application delivery. Controllers
  still have no AKV/serving-Secret permissions, and the hub is not in the data path.
- Successful runner access is not member Workload Identity authorization,
  certificate-chain/name/server-use validation or full end-to-end TLS evidence.
  Existing pod-local and real AFD proof assertions remain unchanged.

## References

- [Reference implementation](https://github.com/Azure/fleet-networking/compare/ci/e2e-afd-cert-access).
- [Reference run](https://dev.azure.com/msazure/CloudNativeCompute/_build/results?buildId=194197150).
  Its unversioned access check completed successfully; no full-run pass or
  verification of the supplied exact version is inferred.
- [Shared resource groups](https://github.com/Azure/fleet-networking/pull/460).
- [CSI fixture](2026-11-23-2121-https-akv-csi-fixture.md).

## Implementation and validation

- `.pipeline/e2e-tests.yaml`: configurable identifiers map to the existing AKV
  environment names, with the supplied exact version pinned by default. An
  AFD-only AzureCLI task uses the existing service connection before setup.
  No new Azure role assignment, resource creation or cleanup operation is added.
- `test/scripts/afd_certificate_test.go`: parse the actual pipeline and execute
  its inline check with a mock Azure CLI and real OpenSSL/Base64. Eight cases
  cover a valid private key, denied read, failing read with valid downstream
  data, malformed encoding/PFX, public-only PFX, and missing/malformed version.
  Separately assert AFD-only gating, ordering, fail-closed setup and unchanged
  service connection. Disposable local unit keys are never live fixtures.
- Updated `test/README.md` and `test/https-origins-certificates.md` to distinguish
  streaming CI-agent access from Go-runner/member CSI delivery and explain the
  independent AKV data-plane permission prerequisite.
- Passed with the repository's configured WSL Go/tool versions:

  ```bash
  go test -count=1 ./test/scripts ./test/fixtures/origintls
  go vet ./test/scripts ./test/fixtures/origintls
  make lint
  ```

- Formatted the new Go test with configured goimports.
- Passed pipeline YAML and pinned-version-format validation, 33 Bash blocks
  (including the pipeline's inline scripts), Markdown fences and 15 local
  links/anchors across three documents, and `git diff --check`.
- Local exact-version verification remains blocked by tenant context. The
  approved CI gate must perform it; no exact-version live pass, new pipeline
  run, permission change or full HTTPS proof is claimed.
