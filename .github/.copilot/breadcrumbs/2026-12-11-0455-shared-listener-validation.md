# Shared single-listener validation

## Requirements and approval

- Reviewer: enforce the one-listener execution limit for HTTP as well as HTTPS,
  and centralize listener acceptance checks in `ValidateListener`.
- User approved the recommendation: "ok go ahead the latest review recommendation."
- Preserve TLS authorization, guarded fail-closed suspension, conflict reporting,
  zero-listener Gateway errors, and defensive provider/model validation.

## Plan and success criteria

1. [x] Add regression coverage for HTTP listeners with distinct hostnames,
   multiple HTTPS listeners, mixed protocols, and zero/single-listener controls.
   Reproduce inconsistent listener acceptance and route attachment.
2. [x] Pass Gateway-wide context into shared listener validation, apply the
   single-listener restriction to both protocols, and update all direct callers.
3. [x] Run affected race suites, vet, configured lint, formatting and whitespace
   checks. Record exact outcomes and remaining limitations.

## Decisions and implementation

- `ValidateListener` currently receives only the Gateway TLS configuration, so
  it cannot enforce listener cardinality. Replace that argument with the Gateway
  spec, retaining the existing origin-TLS capability semantics.
- Keep status construction and conflict reporting in `resolveListeners`.
  The empty-listener Gateway check remains there because no listener exists to
  validate. Provider/model checks remain defense in depth.
- Before: only HTTPS received the explicit controller cardinality error; HTTP
  listeners with different hostnames could be accepted and attached to routes,
  then rejected by AFD provider preflight.
- After: shared validation rejects every listener in a multi-listener Gateway,
  independent of protocol, before acceptance or route attachment.
- Updated the policy-attachment caller and existing HTTPS capability/client-TLS
  rejection tests to pass the Gateway spec. The policy-attachment length guard
  remains necessary before accessing listener index zero.

## Changed files

- `pkg/controllers/hub/gatewayresolver/route.go`: protocol-independent count
  validation shared by listener and route acceptance.
- `pkg/controllers/hub/gateway/listeners.go`: remove HTTPS-only local validation
  and pass the Gateway spec to the shared validator.
- `pkg/controllers/hub/gateway/origintls.go`: update policy-attachment validation.
- `pkg/controllers/hub/gateway/origintls_test.go`: regression table checks
  Gateway/listener acceptance and route attachment for zero/single/multiple
  listeners across both protocols.
- `pkg/controllers/hub/gatewayresolver/origintls_test.go`: adapt existing
  capability and unsupported Gateway TLS tests to the shared API.
- This breadcrumb records approval, implementation and validation.

## Validation

- Red: `go test -count=1 ./pkg/controllers/hub/gateway -run
  "^TestListenerCountConsistentAcrossStatusAndAttachments$"` failed as expected:
  distinct HTTP listeners were accepted, HTTP remained accepted in a mixed
  Gateway, and HTTP/HTTP, HTTPS/HTTPS and mixed Gateways all allowed route
  attachments. Zero/single-listener controls passed.
- Green focused race run passed:
  `go test -race -count=1 ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver -run "^(TestListenerCountConsistentAcrossStatusAndAttachments|TestHTTPSListenerRequiresExplicitBothHopCapability|TestResolveAttachments|TestReconcileGatewayControlPlaneOnly)$"`.
- Full affected race suites passed:
  `go test -race -count=1 ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute`.
  Gateway: 106.944s, including envtest; resolver: 2.897s; HTTPRoute: 2.924s.
  Race runs used `CGO_ENABLED=1` and `KUBEBUILDER_ASSETS` from
  `hack/tools/bin/setup-envtest-release-0.22 use -i 1.35.0 -p path`.
- `go vet ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute` passed.
- `hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute` passed.
- Changed Go files formatted with `hack/tools/bin/goimports-latest -w`.
- `git diff --check` passed.
- No dependencies, public CRDs, RBAC, charts, Azure resource configuration, or
  TLS authorization/suspension behavior changed. No live Azure/E2E execution;
  offline tests do not establish end-to-end traffic or Azure permissions.

## References

- `pkg/controllers/hub/gateway/listeners.go`
- `pkg/controllers/hub/gatewayresolver/route.go`
- `pkg/controllers/hub/gateway/origintls.go`
- `pkg/providers/azure/frontdoor/graph.go`
- Related review: `2026-12-11-0404-shared-origin-degradation.md`.
