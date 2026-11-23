# Separate origin identity scope from the E2E resource scope

## Requirements and approval

- Build 194280374 passed the pinned certificate private-key preflight but failed
  identity lookup before provisioning. The helper incorrectly assumed the
  existing serving identity lived in the test subscription/resource group.
- User supplied the actual identity, test group and vault resource scopes. The
  existing identity and vault are in another subscription from the test group.
  Keep actual resource IDs in ADO/run configuration, not this public change.
- User explicitly approved an `ORIGIN_AKV_IDENTITY_RESOURCE_ID` input, separate
  identity/test command scopes, regression tests and docs. No new live run,
  role grants, shared identity/vault changes or permissions expansion is included.

## Plan and success criteria

1. [x] Add failing regressions for external identity lookup/federation, member
   lookup remaining in the test scope, ID-only input, legacy compatibility,
   malformed/conflicting IDs and fail-closed external cleanup.
2. [x] Parse/validate the explicit managed identity ARM ID. Preserve name-only
   same-test-group behavior. Verify client/tenant and resource ownership exactly;
   never fall back when a supplied ID is invalid or unreadable.
3. [x] Document identity-scoped read/federation permissions and the unchanged
   test-resource/Key Vault boundaries, including the risk of reusing CI identity.
4. [x] Run focused tests, vet, lint, Bash/link/diff checks.

Publish by amending the existing test commit, preserving four commits and
using explicit remote-head leases. Confirm remote heads after publication.

## Implementation and evidence

- Changed `test/scripts/origin-tls-federation.sh`: validate the full managed
  identity ARM ID before Azure access; use its own subscription/group for all
  identity/FIC calls and a separate argument array for member AKS lookups.
  Resource type, UUID, exact path and optional-name consistency are checked.
  The shared identity's client/tenant and existing ownership guards remain.
- Changed `test/scripts/origin_tls_ci_test.go`: external scopes, ID-only and
  case-insensitive IDs, idempotent setup/cleanup, invalid/conflicting IDs before
  any CLI call, and rejected external metadata/credential/cluster mismatches.
  The mock independently enforces identity and test scopes on every command.
- Changed `test/scripts/afd_test.go` to clear the new input in test environments.
- Updated `test/README.md` and `test/https-origins-certificates.md` with the
  full-ID input, compatible name-only path, per-run variables and permissions.
- Initial regression command
  `go test -count=1 ./test/scripts -run "TestHTTPS(ExternalIdentityFederation|IdentityResourceIDRejectsInvalidOrConflictingInput)$"`:
  failed as expected before the fix (external scope unsupported; invalid IDs
  ignored), then covered by the passing package run below.
- `go test -count=1 ./test/scripts ./test/fixtures/origintls`: passed.
- `go vet ./test/scripts ./test/fixtures/origintls`: passed.
- `make lint`: passed.
- `bash -n test/scripts/origin-tls-federation.sh`: passed.
- Changed Markdown fence/link checks: 3 documents, 16 local links/anchors passed.
- `git diff --check`: passed.
- No ADO YAML, controller/API, role grants or Azure global account changes.
  No new live run was queued and cross-subscription live permissions remain
  unverified. Keep actual subscription/client/tenant resource IDs in ADO.

## Boundaries

- Only verified run-prefixed federation on the explicitly selected identity can
  be created/deleted. AKS discovery stays in the test subscription/group.
- Do not change global Azure CLI account context, infer scopes from the vault,
  create identities, alter Key Vault grants or broaden generic resource cleanup.
- Existing client/tenant, run tags, issuer, namespace/subject/audience,
  unrelated-federation preservation and observed-deletion checks remain.
- Successful offline tests do not establish live identity permissions, pod AKV
  access, certificate suitability or a full HTTPS traffic pass.

## References

- [Original pipeline wiring](2026-12-02-1716-https-pipeline-parameters.md).
- [AKS CSI Workload Identity](https://learn.microsoft.com/azure/aks/csi-secrets-store-identity-access#access-with-a-microsoft-entra-workload-id).
