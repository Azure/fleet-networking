# EndpointSliceImport ownership tracking (name-collision fix)

## Requirements and user input

- Handover: a compromised member agent could create an `EndpointSliceExport` with the
  same name as another member's export in its own hub namespace. The hub controller
  matched imports by name only, so reconciling the colliding export overwrote, and
  deleting it withdrew, `EndpointSliceImport`s distributed from the legitimate export.
- Scope: hub `EndpointSliceExport` controller only. Preserve ServiceImport claim
  behavior and multiple members exporting the same Service.
- User asked what happens to legacy imports (no source metadata); the requirement is
  to not infer ownership from the name or member-controlled spec fields.

## Plan

1. [x] Record source export hub namespace, name and UID (from object metadata) as
   annotations on imports the hub creates or updates.
2. [x] Only update or withdraw imports whose recorded source matches the export;
   re-verify inside `CreateOrUpdate` (resource-version guarded update) and delete
   with UID + resourceVersion preconditions.
3. [x] Leave imports from another source untouched; log a conflict and requeue
   after one minute so distribution resumes once the conflict is cleared.
4. [x] Stale UID (same namespace/name, i.e. same member, different UID): take over
   in place (rewrite UID) or withdraw when not needed / on export deletion.
5. [x] Legacy imports without a complete source record: fail closed (never adopted,
   updated or withdrawn); document administrator cleanup.
6. [x] Regression tests (unit with fake client + envtest), docs.

## Decisions

- Stale-UID in-place takeover avoids traffic interruption; it is safe because hub
  namespaces of exports are member-reserved, so same namespace+name means same member.
- Legacy imports freeze at their last-distributed endpoints until an administrator
  verifies and deletes them; the controller then recreates them with source
  annotations (brief interruption possible). Documented in
  `docs/toubleshooting/EndpointSliceImportOwnership.md`.
- `scanForEndpointSliceImports` no longer mutates the caller's `ServiceInUseBy` map.

## Changed files

- `pkg/controllers/hub/endpointsliceexport/controller.go`
- `pkg/controllers/hub/endpointsliceexport/controller_test.go`
- `pkg/controllers/hub/endpointsliceexport/controller_integration_test.go`
- `pkg/controllers/hub/endpointsliceexport/suite_test.go`
- `docs/toubleshooting/EndpointSliceImportOwnership.md`

## Validation

- [x] `go vet ./pkg/controllers/hub/endpointsliceexport`
- [x] `KUBEBUILDER_ASSETS=<envtest 1.35.0> go test ./pkg/controllers/hub/endpointsliceexport -race -count=1`
  (5 unit tests, 13/13 envtest specs pass)
- [x] Mutation check: forcing ownership match makes 7 new subtests fail.
- [x] golangci-lint and goimports on the package are clean.

## Risks

- Legacy imports stop receiving updates after upgrade until cleaned up.
- Conflicts are surfaced via controller logs only (no events/conditions on exports).

## Follow-up: temporary automatic migration

The user chose controller-side, name-only adoption for rollout. This supersedes
the original fail-closed rule only for imports with none of the source annotations.
The user accepts this temporary risk under the assumption that there is no active
exploitation during the migration rollout.

1. [x] Adopt an unannotated import in place only while it is requested and a
   current hub API read finds exactly one matching export, the one being reconciled.
2. [x] Keep ambiguous and partially annotated imports unchanged; never withdraw
   an unowned import. Enforce normal source checks after adoption.
3. [x] Update rollout guidance and run the package tests with envtest and race detection.

The reconciler uses the uncached hub API reader only when adopting. Envtest verifies
that adoption preserves the import UID and refreshes the endpoints. Unit tests
verify that ambiguity and partial metadata block both adoption and withdrawal.
The race-enabled package suite with Kubernetes 1.35.0 assets and `go vet` on the
package and hub manager passed.

A unique current name does not prove historical ownership. Removing the migration
branch later will not undo an incorrect adoption.

## Scope reduction

The user narrowed this PR to the core ownership fix: source annotations, ownership checks,
conflict handling, stale-UID takeover and legacy adoption. Admission policies, accepted-exporter
validation (ServiceImport/InternalServiceExport/Traffic Manager) and live-read hardening were
removed and are kept on branch `backup/pr482-full` for follow-up PRs.

## Review round after scope reduction

- [x] Colliding-export envtest spec also deletes the colliding export in teardown.
- [x] Doc clarifies that ownership checks govern hub reconciliation, not direct API writes.
- Exporter-eligibility validation declined as out of scope (follow-up, see `backup/pr482-full`).
