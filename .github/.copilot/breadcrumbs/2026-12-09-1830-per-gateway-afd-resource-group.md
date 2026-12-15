# Per-Gateway AFD resource group

Approved for a fresh deployment, off main. No legacy migration, cross-subscription support, webhook, or Azure permission changes. The controller-wide group must not default to Fleet's managed resource group.

1. [x] Require and validate Gateway resource-group intent and carry it through resolution.
2. [x] Persist a controller-owned status binding before adding/observing the cleanup finalizer and before ARM writes. Reuse optimistic locking and uncached identity checks.
3. [x] Bind provisioning, observation, safety suspension and finalization to immutable per-operation scopes. Keep independent owner-tag and ARM-ID verification.
4. [x] Remove global configuration and update related deployment, examples and tests.
5. [x] Validate with focused offline tests; no live Azure operations or RP changes.

References: [ownership gate](../../../pkg/controllers/hub/gateway/ownership.go), [cleanup](../../../pkg/controllers/hub/gateway/cleanup.go), [ARM identity](../../../pkg/providers/azure/frontdoor/ownership.go).

Implementation: [parser](../../../pkg/annotations/afd.go), [scope condition](../../../pkg/controllers/hub/gateway/scope.go), [stale-writer regression](../../../pkg/controllers/hub/gateway/scope_test.go).
The `BoundV1` condition records the subscription and owner tuple before the metadata patch. Desired configuration and cleanup no longer share an input: annotation edits cannot change the recorded cleanup group. This assumes ordinary Gateway editors cannot patch the status subresource; trusted administrators must preserve the condition and finalizer.

Changed surfaces include the [manager](../../../cmd/hub-gateway-controller-manager), [scoped provider](../../../pkg/providers/azure/frontdoor/provider.go), [chart](../../../charts/hub-gateway-controller-manager), [operator guide](../../../docs/howtos/gateway-api-afd-configuration.md), and the corresponding CI, Helm, script and private HTTP fixtures.

Validation (Go 1.26.10, offline; all passed):

- `go test -count=1 ./pkg/annotations ./pkg/controllers/hub/gatewaymodel ./pkg/providers/azure/frontdoor ./cmd/hub-gateway-controller-manager`
- `go test ./pkg/controllers/hub/gateway` (Kubernetes 1.35.0 envtest)
- `go test -race -count=5 ./pkg/controllers/hub/gateway -run '^(TestCompetingScopeBindings|TestInvalidGroupCannotReachProvider|TestResumeBindingAfterFinalizerWriteFailed)$'`
- `go test -race -run '^TestGatewayProviderScopesEveryOperation$' ./pkg/providers/azure/frontdoor`
- `go vet` on the five packages above
- `go test -p 2 -count=1 -tags=helm ./test/helm` (isolated Helm plugin directory)
- `go test -p 2 -count=1 ./test/scripts -run '^(TestAFDRenderedInstallation|TestAFDInstallationWithoutATM|TestAFDSetupReaderScope)$'`
- `go test -p 2 -count=1 -tags=e2e ./test/e2e -run '^TestPrivateHTTP'` (offline assertions only)
- `bash -n test/scripts/install-afd.sh`, Helm lint, doc links, example YAML, `git diff --check`

RP !18159676 follow-up: stop supplying the Fleet-managed group via flag/chart, consume the updated image and chart, document the customer annotation, and test deployment without a group setting. A customer-selected group must already exist in the configured subscription and the controller identity needs appropriate access. No legacy migration was requested; private endpoint approval remains with the authorized PLS owner. No Azure RBAC, provisioning, or data-plane behavior was verified live.

## 2026-12-15 rebase onto main

- [x] Rebase #468 onto `19d2f40`, preserving main's TLS support, startup assertion helper, and uncached withdrawal reader.
- [x] Supply the configured subscription in the new TLS and reference-withdrawal unit fixtures; annotate the HTTPS envtest and live-proof Gateways with their AFD resource group and retain that group in the live-proof owner.
- [x] Run affected manager, annotations, Gateway (including Kubernetes 1.35.0 envtest), model, resolver, provider, and script package tests with Go 1.26.10.
- [x] Run Helm tests with `HELM_NO_PLUGINS=1` to avoid an incompatible user-installed plugin; compile E2E tests with `go test -tags=e2e -run '^$' ./test/e2e`.

The initial test run exposed missing TLS fixture scope fields after the rebase; the updated suites pass. No live Azure operations were performed.
