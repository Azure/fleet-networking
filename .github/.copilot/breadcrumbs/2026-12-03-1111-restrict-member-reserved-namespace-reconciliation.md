# Restrict hub reconciliation to member reserved namespaces

## Requirements and user input

Member agents only write EndpointSliceExports, InternalServiceExports, and
InternalServiceImports to their reserved hub namespaces (`fleet-member-*`).
Hub controllers must skip such objects created elsewhere. The user confirmed
that a `fleet-member-` prefix check is sufficient (no exact
`fleet-member-<ClusterID>` binding), asked for shared helpers in
`pkg/common/objectmeta`, and added `hubconfig.HubNamespacePrefix`. Pre-existing
objects outside reserved namespaces are intentionally left unmanaged after
upgrade. Do not run live Azure E2E without separate approval.

## Plan and success criteria

1. [x] Add `objectmeta.IsMemberReservedNamespace` and
   `objectmeta.MemberReservedNamespacePredicate`.
2. [x] Filter primary watches and ServiceImport map functions in the hub
   EndpointSliceExport, InternalServiceExport, and InternalServiceImport
   controllers.
3. [x] Exclude non-reserved InternalServiceExports from the shared
   ServiceImport/TrafficManagerBackend field index; a creator can pre-set the
   finalizer the ServiceImport controller relies on.
4. [x] Move the Gateway API E2E synthetic exports into test-owned reserved
   namespaces; a real member agent deletes exports without a ServiceExport.
5. [x] Define `HubNamespaceNameFormat` from `HubNamespacePrefix` and reuse the
   helper in the gateway resolver and join E2E test.
6. [x] Add regressions that fail without the filters; run targeted tests and lint.

## Before

Hub controllers reconciled these objects in any namespace. An object outside
reserved namespaces could claim a ServiceImport, distribute EndpointSlices to
arbitrary namespaces, add clusters to ServiceImport status, or replace a
member's Traffic Manager endpoint target through the field index.

## Implementation

- Predicates are on `For` only; `WithEventFilter` would also drop ServiceImport
  events from application namespaces.
- Integration fixtures now use `fleet-member-*` namespaces.
- Gateway E2E exports use `fleet-member-<backendNamespace>-{0,1}` with matching
  cluster IDs; they remain non-origins because they are ClusterIP Services.

## Validation and remaining risks

- `go build ./...`, `go vet` of changed packages, and
  `go vet -tags e2e ./test/e2e/...` passed.
- `go test -race -count=1` with envtest 1.35.0 passed for `objectmeta`,
  `hubconfig`, and the hub `endpointsliceexport`, `internalserviceexport`,
  `internalserviceimport`, `serviceimport`, `trafficmanagerbackend`, and
  `gatewayresolver` packages.
- Forcing the helper to accept every namespace made all new regressions fail.
- `GOTOOLCHAIN=go1.26.10 make lint` passed.
- Not run: Azure E2E.
- Open: an export outside reserved namespaces can still make the gateway
  resolver report `ConflictingExports`, and the TrafficManagerBackend export
  watch still enqueues reconciles for such exports.
