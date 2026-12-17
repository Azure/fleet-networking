# Gateway AFD WAF association

## Requirements and approval

- User requested a branch and implementation of user-supplied WAF attachment.
- User approved extending the existing AFD provider, guarded activation,
  replacement/removal, regression tests and documentation. No live Azure work.
- Branch: `feat/gateway-afd-waf-policy`.
- Preserve ownership of externally managed WAF policy definitions.

## Plan and success criteria

1. [x] Add regression checks for security-policy request shape and lifecycle.
2. [x] Reconcile the expected security-policy child using the existing SDK client.
   Observe requested protection before activation/readiness. Suspend ingress before
   changing associations, and never adopt unrelated child inventory.
3. [x] Support annotation replacement/removal without deleting external WAF.
4. [x] Update user documentation and run affected package tests and analysis.

## Decisions and implementation

- Reuse the existing Gateway annotation and normalized model; no new API/provider.
- Start from the existing exclusive, controller-owned Premium AFD profile model.
- Before: valid WAF annotations are parsed but rejected by provisioning preflight.
- After: the existing security-policy client manages exactly one `fleet-waf`
  association for the generated endpoint and `/*`. Mutation requires fresh owned,
  Disabled ingress and an unchanged candidate. Missing, mismatched and pending
  associations block activation/readiness. Stable failed associations can be
  removed or replaced when intent changes.
- Active association changes suspend ingress first. WAF-protected HTTP now uses
  the existing guarded safety path on dependency/protection uncertainty, including
  post-provider revalidation. WAF suspension has its own diagnostic metric label.
- Empty-route withdrawal removes the association before retiring the graph.
- Changed provider files: `waf.go`, `waf_test.go`, `graph.go`, `requests.go`,
  `requests_test.go`, `unsupported_inventory.go`, `staging.go`,
  `http_provision.go`, `withdrawal.go`.
- Changed Gateway files: `dependencies_test.go`, `origintls.go`,
  `origintls_test.go`, `staging.go`, `http_provisioning.go`,
  `http_provisioning_test.go`, `observability.go`, `graph_observability_test.go`.
- Updated configuration guide, chart README, Gateway design and HTTPS proposal.
- Azure validates linked WAF existence, compatibility and association authorization
  when the security-policy operation is submitted; surface SDK failures explicitly.

## Validation and risks

- Go version: `GOTOOLCHAIN=go1.26.10`, matching `go.mod`.
- Passed focused WAF tests and full provider race suite.
- Passed full Gateway race suite with envtest Kubernetes 1.35.0 and annotation
  race suite. An initial combined run failed on a misplaced test declaration;
  that syntax error was corrected and the provider suite subsequently passed.
- Passed `go vet` on the provider, Gateway and annotations packages.
- Final validation:
  - `GOTOOLCHAIN=go1.26.10 KUBEBUILDER_ASSETS=/home/weiweng/.local/share/kubebuilder-envtest/k8s/1.35.0-linux-amd64 go test -race ./pkg/providers/azure/frontdoor ./pkg/controllers/hub/gateway ./pkg/annotations ./cmd/hub-gateway-controller-manager -count=1`
    passed provider, annotations and manager; Gateway initially failed because
    the shared telemetry test helper did not allow the new bounded WAF operation
    label. Updated that allowlist and added a WAF counter-delta assertion.
  - `GOTOOLCHAIN=go1.26.10 go test -race ./pkg/controllers/hub/gateway -run 'TestWAFController|TestPostProvider|TestGatewayDenialRevalidatesOwnershipAndRoute|TestGatewayStagingGuardFailuresAndSkips|TestGatewaySuspensionRejectsUnconfirmedWithdrawal' -count=1`
    passed after the telemetry fix.
  - `GOTOOLCHAIN=go1.26.10 KUBEBUILDER_ASSETS=/home/weiweng/.local/share/kubebuilder-envtest/k8s/1.35.0-linux-amd64 go test -race ./pkg/controllers/hub/gateway -count=1`
    passed the complete Gateway suite, including both envtest specs (96.965s).
  - `GOTOOLCHAIN=go1.26.10 go vet ./pkg/providers/azure/frontdoor ./pkg/controllers/hub/gateway ./pkg/annotations ./cmd/hub-gateway-controller-manager`
    passed after the final code changes.
  - `git diff --check` passed. A standard-library check of added Markdown links
    validated both added nonempty local link targets; no standalone Markdown
    linter was available.
- Live edge enforcement and Azure permissions remain unverified without a
  separately approved Azure environment. External policy enabled state and
  Detection/Prevention mode are not controller-owned or readiness guarantees.
- Originally required explicit WAF deployment Succeeded. Superseded by the
  approved [CI convergence fix](2026-12-15-2105-waf-ci-fixes.md): successful
  provisioning and exact association remain mandatory, while non-failed
  deployment projections are advisory and enforcement needs live proof.

## References

- [WAF design](../../../docs/design/gep-1748-gateway-api.md#optional-waf)
- [Provider lifecycle](../../../pkg/providers/azure/frontdoor/http_provision.go)
