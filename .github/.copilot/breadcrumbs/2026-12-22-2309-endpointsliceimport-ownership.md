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

## PR #482 security follow-up

The user approved addressing the two security comments and explicitly leaving the
cached-read cleanup race and staged chart rollout comments unfixed.

1. [x] Reserve `EndpointSliceImport` spec/source writes and deletes through the
   admission policy, while allowing metadata-only member updates and namespace
   cleanup.
2. [x] Derive cluster IDs from the reserved hub namespace in both hub status
   writers and verify identity at traffic consumers.
3. [x] Add targeted admission and cluster-identity regression tests; update
   rollout/ownership documentation; run affected tests and lint.

The policy denies non-hub create/delete and spec/source-annotation changes;
`system:kube-controller-manager` remains exempt for namespace cleanup. The
ServiceImport and InternalServiceExport writers now use the member ID encoded
in the reserved namespace. EndpointSlice distribution and Traffic Manager
selection use that namespace-derived ID, with Traffic Manager endpoint names
also using the verified status identity.

Race-enabled tests passed for hub ServiceImport, InternalServiceExport,
EndpointSliceExport (including VAP envtest), and Traffic Manager controllers,
as well as hubconfig. Chart contract tests, Helm lint, `go vet`, golangci-lint,
and `git diff --check` passed. The stale cached-read cleanup race and staged
chart rollout suggestions were intentionally not changed per user request.

## PR #482 review follow-up

The user approved replacing automatic adoption with a verified operator backfill
and protecting source metadata at admission.

1. [x] Reserve import creation and changes to source annotations for the hub
   networking controller; preserve member finalizer and metrics updates.
2. [x] Remove name-only adoption; keep unowned imports unchanged and document
   verified in-place backfill and the admission rollout requirement.
3. [x] Validate the Helm policy against an API server and rerun the controller suite.

The hub networking chart installs the policy and binding, and requires Kubernetes
1.30+. Non-Helm deployments must install equivalent protection before rollout.
The race-enabled controller suite passed with Kubernetes 1.35.0 envtest, including
the rendered policy test and in-place refresh after verified backfill. Helm lint,
focused `go vet`, and `git diff --check` passed. No managed Fleet rollout was tested.

### Legacy adoption restored

The user chose to keep temporary name-only adoption in normal reconciliation and remove it
later, accepting the LIST-to-update race and the lack of historical provenance. The admission
policy stays. Adoption still requires an accepted exporter and exactly one same-name export.

## PR #482 additional review follow-up

The user approved addressing all four new review comments.

1. [x] Require member ownerReferences to remain unchanged; exempt only the kube-system namespace-controller identity for DELETE.
2. [x] Rebuild ServiceImport membership from eligible exports in known member namespaces so legacy IDs are removed during normal reconciliation.
3. [x] Use namespace-derived cluster identity in the Traffic Manager export event handler.
4. [x] Add admission, legacy-deletion, and event-handler regression coverage; run focused controller and chart checks.

Plan: track membership by listing exports in namespaces derived from current ServiceImport members plus the export being reconciled, then retain only active exports whose service and ports match the import. Rebuild during both update and deletion so pre-upgrade IDs cannot linger.

Changed files: the hub admission policy and chart README; InternalServiceExport membership reconciliation and unit/envtest coverage; Traffic Manager event handling and regression coverage; this breadcrumb.

Validation passed:

- Full envtest-backed packages: `internalserviceexport`, `trafficmanagerbackend`, and `endpointsliceexport` (including admission policy checks).
- `go vet` and configured `golangci-lint` on all three packages.
- `go test -tags=helm ./test/helm` and `helm lint charts/hub-net-controller-manager`.
- `git diff --check`.

## PR #482 next review round

The user approved addressing six new comments and explicitly wants legacy EndpointSliceImport adoption to remain automatic in normal reconciliation.

1. [x] Require a live, processed InternalServiceExport matching the ServiceImport and ports before distributing or adopting an EndpointSliceImport; keep retry/event-driven automatic migration.
2. [x] Deduplicate namespace-derived cluster IDs while ServiceImport resolves multiple exports in one member namespace.
3. [x] Resolve InternalServiceExport membership from the service-reference index, preserving existing member order where possible.
4. [x] Make Traffic Manager ignore inactive, unprocessed, or port-mismatched exports and report multiple eligible exports in one cluster as ambiguous.
5. [x] Document the dedicated namespace-controller service-account prerequisite without broadening the policy exemption.
6. [x] Add targeted regressions; run affected suites, lint, and vet; reply to/resolve all six review threads.

Automatic adoption remains enabled; the new eligibility check only prevents stale ServiceImport status from claiming an ineligible source.

Validation passed:

- Envtest-backed package suites: `endpointsliceexport`, `internalserviceexport`,
  `serviceimport`, and `trafficmanagerbackend`.
- `go vet` on the four affected hub packages and repository-configured `make lint`
  with `GOTOOLCHAIN=auto`.
- `git diff --check`.

## PR #482 review loop (round 1)

The user delegated an iterative loop: fix the new Copilot review comments, request another Copilot review, and repeat until no comments remain, keeping CI green.

1. [x] Keep already accepted, still-matching peers in ServiceImport membership while their conflict condition catches up to a new generation; new members still need a fresh condition.
2. [x] Skip the InternalServiceExport lookup when no EndpointSliceImport writes are needed; find candidates through the cached service-reference index and verify them with live reads.
3. [x] Requeue Traffic Manager backends when an export starts deleting, is deleted, or changes finalizer/ports; cover ambiguity recovery without a ServiceImport update.
4. [x] Wait for the backend to report Pending before marking an export processed in metrics-ordering integration specs.

Validation passed: envtest-backed `endpointsliceexport`, `internalserviceexport`, and `trafficmanagerbackend` suites; `go vet ./pkg/controllers/hub/...`; `make lint` with `GOTOOLCHAIN=auto`; `git diff --check`.

## PR #482 review loop (round 2)

- [x] ESE: once the source is confirmed ineligible (cluster dropped from ServiceImport and no active
  InternalServiceExport), withdraw existing imports recorded as distributed from this export (exact or stale UID)
  with delete preconditions; legacy/other-source imports are untouched. Test: "confirmed ineligible export
  withdraws only its own imports".
- [x] TM: deleting, port-mismatched or conflicted exports mark their cluster invalid instead of blocking the whole
  backend, so healthy peers keep reconciling and the ineligible cluster's endpoint is removed. Exports still awaiting
  processing (no finalizer / condition for an older generation / missing) keep the pre-existing Unknown short-circuit.
  Test: `TestValidateAndProcessServiceImportForBackendDoesNotBlockOnIneligibleCluster`.
- [x] ISE: `handleUpdate` writes `Conflict=False` before publishing membership; rebuild confirms accepted peers that
  look ineligible in the cache with a live `APIReader` read (wired from `mgr.GetAPIReader()`). Peers outside member
  namespaces are skipped. Test: `TestHandleDeleteConfirmsStaleAcceptedPeerWithLiveRead`.
- [x] Validation: envtest suites for endpointsliceexport, internalserviceexport, trafficmanagerbackend; go vet;
  make lint; git diff --check.

## PR #482 review loop (round 3)

- [x] Hub chart: new `internalserviceexport-admission.yaml` VAP denies non-hub writes to
  `internalserviceexports/status` and adding/removing the hub cleanup finalizer; member spec/metadata
  updates, create and delete stay allowed. Admission envtest spec added; README and ownership doc updated.
- [x] ESE: when the ServiceImport is missing or has no clusters, withdraw owned imports if the source namespace
  has no live, non-deleting InternalServiceExport for the owner Service (`withdrawImportsIfServiceUnexported`,
  sharing `withdrawOwnedEndpointSliceImports` with deletion). Regression subtests cover removed and still-present
  service exports.
- [x] Validation: endpointsliceexport envtest suite (incl. admission specs), go vet, make lint, git diff --check.

## Review round 4

- [x] Helm chart test decodes multiple named `ValidatingAdmissionPolicy`/bindings (ESI + ISE policies).
- [x] TM: a cluster with a pending candidate is never marked invalid by an ineligible duplicate; reconciliation waits instead of deleting the working endpoint.
- [x] ESE: eligibility and "service unexported" checks list InternalServiceExports live (namespace-scoped, filtered in memory) instead of the cached index, so a stale cache cannot trigger a withdrawal. Removed the unused ISE index plumbing.
- Validation: helm tests and focused unit tests pass locally; full envtest suites run in CI.
