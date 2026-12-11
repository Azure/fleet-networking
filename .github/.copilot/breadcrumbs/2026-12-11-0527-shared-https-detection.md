# Shared HTTPS detection

## Requirements and approval

- Reviewer requested shared HTTPS detection instead of repeated listener-count
  and protocol expressions in events and HTTP/HTTPS flow selection.
- User approved: "ok go ahead with the recommendation".
- Preserve exactly-one-HTTPS semantics for Gateway API objects and normalized
  models. Capability, validation, ownership and authorization remain separate.
- Safety suspension must still detect any HTTPS listener in an invalid/mixed
  Gateway. Add a brief comment explaining why this guard intentionally differs.
- The user's brief-comment and critical-logging preference applies to this PR.
  Keep existing bounded logging at external-operation and persisted-status
  boundaries; pure classification does not warrant additional log calls.

## Plan and success criteria

1. [x] Extract two small package-local predicates, replacing equivalent
   Gateway/model expressions without generics or cross-layer abstractions.
2. [x] Cover HTTPS events after successful status persistence and mixed-listener
   uncertainty suspension using existing fixtures and lifecycle tests.
3. [x] Run affected race/envtest, vet, lint, formatting and whitespace checks;
   record results and amend the separate review-fix commit.

## Implementation and validation

- Added `isHTTPSGateway` and `isHTTPSModel` in `listeners.go`, with a brief
  classification-versus-validation comment. These intentionally use the exact
  preexisting single-listener/protocol predicates without capability checks.
- Updated equivalent selection in `controller.go`, `http_provisioning.go`,
  `observability.go` and `origintls.go`. Policy attachment retains short-circuit
  protection before accessing listener index zero.
- `staging.go` retains its any-HTTPS safety predicate unchanged, with a brief
  comment explaining invalid/mixed intent and already-serving ingress.
- Extended `TestControllerEarlyInventoryFailureSuspendsOnlyHTTPS` with a
  generation-changing mixed-listener update after successful HTTPS programming.
  Both route and namespace inventory failures still suspend owned HTTPS, never
  provision invalid intent, and clear stale readiness.
- Added `TestHTTPSProgrammedEventFollowsPersistedStatus` alongside existing
  lifecycle tests: HTTPS success emits the HTTPS event once, status failure emits
  no readiness event, and stable reconciliation does not repeat the event.
- No extra predicate-level logging: existing bounded logs at provider,
  safety-suspension, persistence and reconciliation boundaries are retained.
- Focused race run passed (3.980s):
  `go test -race -count=1 ./pkg/controllers/hub/gateway -run "^(TestHTTPSProgrammedEventFollowsPersistedStatus|TestHTTPControllerEventsFollowPersistedStatus|TestControllerEarlyInventoryFailureSuspendsOnlyHTTPS|TestTLSEarlyInventoryFailureDoesNotSuspendAfterOwnershipLoss|TestGatewayTLSPolicyReadFailureIsLogged|TestListenerCountConsistentAcrossStatusAndAttachments|TestPostProviderPolicyChangeSuspendsOwnedHTTPS)$"`.
- Full Gateway race suite, including envtest, passed (107.970s):
  `go test -race -count=1 ./pkg/controllers/hub/gateway`.
- `go vet ./pkg/controllers/hub/gateway` passed.
- Initial configured lint identified repeated `"HTTP"` literals introduced by
  the expanded test. Reused the Gateway API protocol constants; no production
  behavior changed. The same focused race command passed again (3.846s).
- `hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway` passed after that test-only correction.
- Race runs used `CGO_ENABLED=1` and `KUBEBUILDER_ASSETS` from
  `hack/tools/bin/setup-envtest-release-0.22 use -i 1.35.0 -p path`.
- Changed Go files formatted with `hack/tools/bin/goimports-latest -w`.
- `git diff --check` passed.
- This is a behavior-preserving refactor; no
  authorization, certificate verification, Azure requests or capability changes
  are intended. No dependencies, APIs, manifests, RBAC or chart changes.
- No live Azure/E2E execution; offline tests do not establish end-to-end traffic
  or Azure permissions.

## References

- `pkg/controllers/hub/gateway/listeners.go`
- `pkg/controllers/hub/gateway/controller.go`
- `pkg/controllers/hub/gateway/http_provisioning.go`
- `pkg/controllers/hub/gateway/observability.go`
- `pkg/controllers/hub/gateway/origintls.go`
- `pkg/controllers/hub/gateway/staging.go`
- Related review: `2026-12-11-0519-default-certificate-intent.md`.
