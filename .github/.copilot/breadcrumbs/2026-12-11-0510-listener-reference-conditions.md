# Listener reference conditions

## Requirements and approval

- Reviewer requested one listener-error block and reference conditions based on
  the typed validation reason.
- User approved: "ok go with recommendation and commit/amend and give reviewer response".
- Confirmed invalid certificate configuration or route kinds must report
  `ResolvedRefs=False` with the specific reason and message.
- Other listener validation failures must not mark nonexistent references
  unknown merely because TLS configuration exists. Actual unevaluated certificate
  references retain `Unknown/Pending`.
- Preserve acceptance rejection, conflict reporting, TLS enforcement and the
  existing guarded fail-closed behavior.

## Plan and success criteria

1. [x] Add regression cases for known reference failures, unevaluated references,
   unrelated validation errors and valid HTTP/HTTPS listeners; reproduce failures.
2. [x] Consolidate listener-error handling and map reference conditions by typed
   reason, with an explicit fallback for actual unevaluated references.
3. [x] Run affected tests, vet, configured lint, formatting and whitespace checks.
   Record results, amend the separate review-fix commit and provide a reviewer reply.

## Implementation and changed files

- `pkg/controllers/hub/gateway/listeners.go`: a single listener-error block
  extracts the typed reason, rejects acceptance, and maps known reference errors
  to `False` with the same diagnostic. Other errors retain `True` for nonexistent
  references or `Unknown/Pending` for actual unevaluated certificate references.
  The no-reference message is protocol-neutral.
- `pkg/controllers/hub/gateway/origintls_test.go`: focused status table covers
  valid HTTP/HTTPS, unrelated HTTP-port and HTTPS-selector/count errors, known
  certificate/route-kind errors, and disabled HTTPS with/without actual references.
- `pkg/controllers/hub/gateway/controller_test.go`: narrow the existing
  HTTP-only unevaluated-reference assertion to real certificate references and
  check the pending reason.
- This breadcrumb records approval and validation. No provisioning or validation
  rules, external reads, ownership checks, retries or Azure operations changed.

## Validation and limitations

- Red: `go test -count=1 ./pkg/controllers/hub/gateway -run
  "^TestListenerReferenceConditionsFollowValidationReason$"` failed in five
  expected cases: selector/count/disabled-HTTPS errors incorrectly reported
  nonexistent references as unknown; a known invalid certificate reference
  remained unknown; missing HTTPS certificate configuration claimed resolved.
  Valid listeners, route-kind failure, unrelated HTTP-port failure and actual
  unevaluated-reference controls passed.
- Green focused race run passed (2.347s):
  `go test -race -count=1 ./pkg/controllers/hub/gateway -run "^(TestListenerReferenceConditionsFollowValidationReason|TestListenerCountConsistentAcrossStatusAndAttachments|TestReconcileGatewayControlPlaneOnly)$"`.
- Full Gateway race suite, including envtest, passed (106.166s):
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
- `pkg/controllers/hub/gatewayresolver/route.go`
- Related review: `2026-12-11-0455-shared-listener-validation.md`.
