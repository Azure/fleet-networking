# Default certificate configuration intent

## Requirements and approval

- Reviewer requested that `DefaultCertificate` describe configuration intent,
  independent of overall listener validation.
- User approved deriving it from HTTPS plus the explicit Fleet default-certificate
  option: "go ahead with the recommendation and commit/amend and give review response".
- Brief clarifying comments and logging at critical points apply to this PR only,
  as explicitly confirmed by the user.
- Preserve `Accepted=False` as the provisioning gate, supported TLS configuration,
  ownership checks and guarded fail-closed behavior.

## Plan and success criteria

1. [x] Add regression coverage for explicit certificate intent despite unrelated
   rejection or disabled TLS, missing/false options, nil TLS, and HTTP gating.
   Verify rejected intent never reaches provisioning and is observable.
2. [x] Derive intent from configuration, add a brief boundary comment, and enrich
   existing persisted-status logging rather than logging inside retryable resolution.
3. [x] Run affected race/envtest, vet, lint, formatting and whitespace checks;
   record results, amend the separate review-fix commit and provide a reviewer reply.

## Implementation and changed files

- `pkg/controllers/hub/gateway/listeners.go`: derive the model flag from HTTPS
  and `tls.options["networking.fleet.azure.com/afd-default-certificate"] == "true"`,
  with a nil-TLS guard. A brief comment distinguishes intent from the existing
  acceptance/provisioning gate.
- `pkg/controllers/hub/gateway/observability.go`: enrich the existing V(2)
  persisted-status log with `accepted` and `acceptedReason`. This exposes listener
  rejection at the successful persistence boundary, outside optimistic retries,
  without additional logs or raw configuration/certificate/error payloads.
- `pkg/controllers/hub/gateway/origintls_test.go`: focused intent/acceptance
  regression table covers valid HTTPS, unrelated invalid route kinds, capability
  disabled, missing/false options, nil TLS, and the HTTPS protocol guard.
- `pkg/controllers/hub/gateway/observability_test.go`: real reconciliation
  verifies listener rejection logs the acceptance cause exactly once and makes
  zero provisioning/withdrawal calls on a never-provisioned Gateway.
- This breadcrumb records approval and validation. No validation, authorization,
  ownership or Azure provisioning rules changed.

## Validation and limitations

- Red: `go test -count=1 ./pkg/controllers/hub/gateway -run
  "^(TestListenerDefaultCertificateReflectsIntent|TestGatewayListenerRejectionIsLoggedWithoutProvisioning)$"`
  failed as expected: unrelated validation and disabled capability cleared
  explicit certificate intent; persisted rejection logs omitted acceptance.
  Valid HTTPS and missing/false/nil/HTTP controls passed, as did the zero-provider
  assertion for rejected intent.
- Green focused race run passed (2.431s):
  `go test -race -count=1 ./pkg/controllers/hub/gateway -run "^(TestListenerDefaultCertificateReflectsIntent|TestGatewayListenerRejectionIsLoggedWithoutProvisioning|TestGatewayReconciliationProgressLogs|TestListenerReferenceConditionsFollowValidationReason|TestGatewayTLSPolicyReadFailureIsLogged)$"`.
- Full Gateway race suite, including envtest, passed (108.635s):
  `go test -race -count=1 ./pkg/controllers/hub/gateway`.
  Race runs used `CGO_ENABLED=1` and `KUBEBUILDER_ASSETS` from
  `hack/tools/bin/setup-envtest-release-0.22 use -i 1.35.0 -p path`.
- `go vet ./pkg/controllers/hub/gateway` passed.
- `hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway` passed.
- Changed Go files formatted with `hack/tools/bin/goimports-latest -w`.
- `git diff --check` passed.
- No dependencies, APIs, manifests, RBAC or chart changes. No live Azure/E2E
  execution; offline tests do not establish end-to-end traffic or Azure permissions.

## References

- `pkg/controllers/hub/gateway/listeners.go`
- `pkg/controllers/hub/gateway/controller.go`
- `pkg/controllers/hub/gateway/observability.go`
- Related review: `2026-12-11-0510-listener-reference-conditions.md`.
