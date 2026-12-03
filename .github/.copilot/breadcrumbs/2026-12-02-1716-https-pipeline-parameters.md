# HTTPS parameters in the existing ADO pipeline

## Requirements and approval

- User requested a full AFD TLS test through definition 489143 and asked:
  "why not use the same pipeline with AFD and HTTPs parameters wired?"
- Reuse the current pipeline and existing AFD job; preserve HTTP defaults.
- User states the AKV-readable identity already exists and identifiers can be
  configured in ADO. Do not create another identity or grant Key Vault access.
- No live run is approved until the exact subscription/resource-group scope,
  required configuration and setup/test/cleanup operations are verified.

## Plan and success criteria

1. [x] Add default-off `afdOnly` and `enableOriginTLS` parameters, explicitly
   derive TLS flags per job and select the existing HTTPS proof when enabled.
2. [x] Enable CSI/OIDC only on TLS members. Before provisioning, verify an
   existing shared-RG managed identity against configured client/tenant IDs.
   Manage only run-scoped federated credentials with exact issuer/subject/
   audience verification; preserve the identity, vault and existing grants.
3. [x] Ensure failure cleanup recognizes this run's exact HTTPS namespace while
   retaining hub-UID and ownership checks. Remove verified federation before AKS.
4. [x] Add offline lifecycle/configuration regressions, update docs and run
   focused tests/vet/lint/YAML/Bash checks.
5. [x] Preview ADO without starting a live run.

## Decisions

- ADO non-secret variables provide `ORIGIN_TLS_HOSTNAME`,
  `ORIGIN_AKV_TENANT_ID`, `ORIGIN_AKV_CLIENT_ID`, and
  `ORIGIN_AKV_IDENTITY_NAME`. The identity must already exist in the shared E2E
  resource group; the job may not change identities in another scope.
- CI chooses a unique `https-proof-<E2E_RUN_ID>` namespace before federation.
  Local manually preauthorized fixture namespace behavior remains unchanged.
- Only member clusters get CSI/OIDC/Workload Identity flags, never the hub.
- Missing/unverifiable prerequisites fail closed. No fallback to node identity,
  runner-local keys, application TLS Secrets, HTTP, or new role grants.
- Full proof means the existing `afd-private-https-proof` scenario, not the
  entire unimplemented certificate-negative/rotation matrix.

## Implementation and validation

- Changed `.pipeline/e2e-tests.yaml`, `test/scripts/aks-shared-vnet.sh`,
  `test/scripts/cleanup-shared-group.sh`, `test/scripts/afd_test.go`,
  `test/README.md` and `test/https-origins-certificates.md`.
- Added `test/scripts/origin-tls-federation.sh` and
  `test/scripts/origin_tls_ci_test.go`. The helper checks identity scope/client/
  tenant, rejects run-owned identities, verifies member IDs/run tags/issuers,
  refuses conflicting credentials and observes creation/deletion. Unrelated
  federation is preserved, and malformed/unreadable inventories fail closed.
- `go test -count=1 ./test/scripts ./test/fixtures/origintls ./test/e2e/framework`:
  passed, including mocked federation failures, idempotency, CSI flags and
  HTTPS profile cleanup/foreign-hub rejection.
- `go vet ./test/scripts ./test/fixtures/origintls ./test/e2e/framework`: passed.
- `go test -tags=e2e ./test/e2e -run "^$"`: passed (compile only).
- `make lint`: passed. Initial goconst failure resolved by reusing `enabled`.
- Azure CLI `--help` metadata: AKS CSI/OIDC/WI and federated-credential
  create/list/delete options passed; no Azure resource operations were invoked.
- Pipeline YAML, 9 inline Bash blocks, 15 shell scripts, 3 Markdown documents
  and 17 local links/anchors passed. Unrelated Windows CRLF scripts failed the
  initial raw-file Bash check; final syntax checks normalize LF in memory,
  matching Linux checkout behavior, without modifying those files.
- `git diff --check`: passed.
- Definition 489143 preview on trusted upstream commit `290f182`: passed for
  defaults and for `afdOnly=true, enableOriginTLS=true`. Defaults retain all
  five jobs with TLS false; HTTPS mode gates out non-AFD jobs and enables TLS
  only in `shared_vnet_afd`. Preview created no run or Azure test resources.
- Published the wiring to both upstream and fork branches, retaining four
  commits. Final evidence-only amendment preserves the tested pipeline content.

## Remaining live risks

- No full live run has been queued. Actual ADO identity/hostname variables and
  AKV pod access are not verified; local AKV authentication remains unsuitable.
- The identity must already be in the approved shared resource group and have
  AKV data-plane read access. The service connection must be authorized for
  federation on it. No permission grants are added by this change.
- Two federation slots are used per concurrent run. Unverifiable cleanup stops
  rather than deleting shared/foreign resources, and may need operator action.

## References

- [CSI fixture](2026-11-23-2121-https-akv-csi-fixture.md).
- [AKV preflight](2026-12-02-1547-afd-certificate-access-preflight.md).
- [AKS Workload Identity](https://learn.microsoft.com/azure/aks/workload-identity-deploy-cluster?pivots=azure-cli).
