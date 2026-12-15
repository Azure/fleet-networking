# Shared HTTP and HTTPS origin degradation reporting

## Requirements and approval

- User approved shared, bounded HTTP/HTTPS readiness reporting and diagnostic-only
  HTTP exclusion tracking. Preserve routing, origin selection, TLS enforcement,
  reduced-capacity totals, bounded member samples and condition-message limits.
- User additionally requested repository-style critical-path logging across this
  PR and inclusion of required fixes in the existing separate review-fix commit.
- Starting review-fix head: `f34a3c60d3023aa38d5a20b39b4933f84a95474d`.
  Preserve its parent refactor `8b7e8c854716964e6a1059a08fc51d339817a7b3`.

## Plan and success criteria

1. [x] Add failing regressions for HTTP exclusion diagnostics, model validation,
   persisted degraded readiness and unchanged Azure request graphs.
2. [x] Share bounded HTTP/HTTPS readiness formatting and collect HTTP eligibility
   diagnostics without changing selection, weights, validation or TLS guarantees.
3. [x] Review PR-wide critical-path structured logging; fix material omissions
   using existing helpers, without certificate/key data or noisy per-object logs.
4. [x] Run affected package tests, Gateway envtest/race coverage, configured
   analysis/lint and changed-doc checks. Record exact outcomes and limitations.
5. [x] Prepare the tested changes for amendment into the separate review-fix
   commit. Final delivery checks verify its original refactor parent, required
   trailers and clean worktree; the containing commit identifies these fixes.

## Decisions and before/after behavior

- Previously only HTTPS populated exclusion diagnostics and reported reduced
  capacity. HTTP continued with healthy peers but did not expose those omissions.
- Missing/deleting HTTP exports remain skippable while ServiceImport aggregation
  catches up. They gain an `ExportUnavailable` diagnostic; HTTPS incomplete
  inventory remains a hard resolution failure.
- Unready discovery and missing/deleting member namespaces gain HTTP diagnostics.
  Administratively zero-weight or no-longer-selected members are not degradation.
- HTTP exclusion metadata is not TLS authorization. HTTP must continue rejecting
  TLS target/provenance fields, and HTTPS must retain policy/identity checks.
- Readiness describes observed configuration, not certificate health or live
  delivery. Keep HTTPS's isolation qualifier distinct from HTTP eligibility data.
- No live Azure operations or E2E resource lifecycle changes are approved.

## Implementation and validation

- Regression-first runs reproduced missing HTTP discovery/export/namespace
  diagnostics, model rejection of HTTP exclusions, missing persisted HTTP
  reduced-capacity status, and rejection of an otherwise identical Azure graph.
- Logging regressions reproduced mislabeled HTTPS progress and unlogged
  authorized TLS safety-suspension attempts, including status conflict/failure
  and denied-suspension cases. Ownership-loss controls require no attempt log.
- Logging audit covers startup/capability selection, required informer readiness,
  policy reconciliation, resolution/staging, provider lifecycle/error propagation,
  safety suspension, persisted status/events, owned cleanup/finalization, and
  TLS test-runner/public-certificate diagnostics. Provider/planner errors bubble
  to controller-level logging; do not duplicate them at every SDK call.
- Added explicit TLS policy-operation failures, correct HTTPS progress labeling,
  startup capability context, and safety-suspension progress/failure/metrics.
  New logs use fixed operation labels, bounded classified causes and observed
  suspension state, never policy/Secret objects, keys or raw SDK error payloads.
- Focused reporting/logging regressions passed across resolver, model, provider
  and Gateway packages. Package vet passed. The first configured lint run found
  duplicated test literals; reusing existing protocol/cluster identifiers fixed
  them, and all affected package lint passed.
- Full race run passed resolver (3.669s), model (1.222s), Front Door (49.819s),
  HTTPRoute (3.015s) and manager (2.064s). Gateway envtest itself passed both specs
  (91.439s), but the package failed because its bounded metric-label allowlist
  lacked the newly recorded `suspend_uncertain_tls` operation. Updated the
  allowlist and added per-attempt metric delta assertions, including no samples
  on lost ownership. The final complete Gateway race/envtest run passed (103.634s),
  as did its final vet/lint run. Both integration specs ran, with no skipped specs.
- No production Azure provider changes are needed: a regression verifies that
  adding HTTP exclusion metadata preserves the complete Azure request graph and
  capacity exactly. Missing inventory remains fatal for HTTPS; HTTP unavailable
  peers remain skippable and last-origin loss still withdraws.

## Final validation and delivery

The following commands ran in WSL from the repository root, using the existing
Makefile-configured Go tools. No dependency, CRD or generated API changes were
needed. Envtest used the already-installed Kubernetes 1.35.0 assets:

```bash
assets=$(hack/tools/bin/setup-envtest-release-0.22 use -i 1.35.0 -p path)
CGO_ENABLED=1 KUBEBUILDER_ASSETS="$assets" go test -race -count=1 ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/gatewaymodel ./pkg/providers/azure/frontdoor ./pkg/controllers/hub/gateway ./pkg/controllers/hub/httproute ./cmd/hub-gateway-controller-manager
```

The combined command passed five packages and exposed the Gateway metric-label
catalog failure described above. After updating the bounded label catalog and
adding per-attempt assertions, the exact affected package rerun passed:

```bash
CGO_ENABLED=1 KUBEBUILDER_ASSETS="$assets" go test -race -count=1 ./pkg/controllers/hub/gateway
```

Analysis commands passed; Gateway vet/lint were repeated after the test-catalog
update and passed again:

```bash
go vet ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewaymodel ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute ./pkg/providers/azure/frontdoor
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewaymodel ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute ./pkg/providers/azure/frontdoor
```

Changed Go files were formatted with `hack/tools/bin/goimports-latest -w`.
Windows documentation and whitespace commands passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md docs\howtos\gateway-api-afd-configuration.md .github\.copilot\breadcrumbs\2026-12-11-0404-shared-origin-degradation.md
git diff --check
```

Changed files comprise the shared readiness formatter/tests, resolver/model
diagnostics/tests, a provider request-equivalence regression, structured Gateway
policy/suspension logging and metrics/tests, startup capability logging, the
design/customer verification guidance, and this breadcrumb.

No live Azure or traffic E2E tests ran. Offline tests do not establish Azure
permissions, propagation, certificate health or live application delivery.
No remote push or review-thread resolution is included.

## References

- [Previous review fixes](2026-12-11-0014-remove-origin-tls-crd-preflight.md).
- [HTTPS proposal](../../../docs/design/gep-1748-https-origins-proposal.md).
- [Gateway implementation](../../../pkg/controllers/hub/gateway/controller.go).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
