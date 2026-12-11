# Preserve HTTPS suspension on inventory uncertainty

## Requirements and approval

- Review finding: HTTPRoute-list and route-Namespace read errors return from
  `stageGraph` before its existing TLS uncertainty suspension handler.
- Review finding: pending ARM origin inventory is converted to a nil error,
  bypassing deferred HTTPS suspension before excluded-origin absence is verified.
- User approved reproducing and fixing both findings, preserving HTTP behavior,
  asynchronous disabled staging, denial staging and ownership checks, then
  folding the verified changes into the hub-only refactor commit.
- User additionally asked whether both findings are valid. Source inspection
  confirms both control-flow gaps; regression reproduction follows below.
- No live Azure operations or pipeline restart are authorized.

## Plan and success criteria

1. [x] Add focused controller/provider regressions and reproduce both gaps.
2. [x] Route early HTTPS inventory errors through the existing guarded
   suspension path without replacing an already staged reference denial.
3. [x] Retain pending inventory errors for enabled HTTPS ingress so deferred
   suspension runs; preserve pending/no-error behavior for disabled staging
   and HTTP.
4. [x] Run affected tests, Gateway race/envtest, vet/lint, shell-independent
   documentation checks and whitespace checks.
5. [x] Back up history, fold into the refactor commit with required trailers,
   publish with exact-head leases and verify PR #450 and clean local state.

## Decisions and before/after behavior

- This is failed **hub inventory retrieval**, not a member heartbeat or
  time-based expiry. No member freshness deadline is introduced.
- Before: either early read failure or pending origin inventory can leave
  enabled HTTPS ingress in place despite unverified routing/isolation.
- After: the existing owned-endpoint suspension is attempted, errors
  remain visible and retryable, and readiness does not claim successful delivery.
- Existing current UID/generation, class controller, hub identity and finalizer
  checks remain prerequisites. No resource adoption or broader write authority
  is introduced.
- Disabled staging must remain asynchronous; an origin update is not itself a
  reason to fail a safely disabled graph.
- Neither controller status nor an accepted suspend request proves immediate
  cessation of traffic; ARM/edge propagation remains asynchronous.

## Implementation and validation

- Reproduced both controller failures: after programming HTTPS, injected
  HTTPRoute-list and route-Namespace read errors left withdrawal calls at zero.
  HTTP and finalizer-loss controls passed.
- Reproduced provider failure with an excluded member's origin still present
  and a retained origin Updating: result was Pending with nil error and no
  suspension. Disabled HTTPS and HTTP controls passed after keeping the HTTP
  fixture free of TLS-only exclusion metadata.
- Focused regressions passed after routing early errors through the same
  TLS-gated ownership checks and preserving pending errors for enabled HTTPS.
- Added repeated-failure coverage, HTTP with TLS capability enabled, current
  finalizer-loss protection and preservation of a confirmed denial alongside
  unrelated namespace-read failure.
- Initial configured lint rejected the added inline condition because
  `ReconcileHTTPPreview` exceeded its cyclomatic complexity limit (33 > 30).
  Moved the pending-error decision into the existing inventory-progress helper;
  no suppression or limit change was introduced. Repeated provider race tests,
  both package vet checks and configured lint passed.
- No live Azure operations ran. Mocked ARM tests prove request ordering and
  error propagation, not immediate endpoint disabling or edge traffic cessation.

### Exact checks and results

The following commands ran through WSL from the repository root unless noted:

```sh
# Failed before the fix for the two HTTPS early reads and enabled HTTPS inventory;
# passed after the fix. HTTP, disabled HTTPS and finalizer-loss controls passed.
go test -count=1 ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor -run "^Test(ControllerEarlyInventoryFailureSuspendsOnlyHTTPS|TLSEarlyInventoryFailureDoesNotSuspendAfterOwnershipLoss|PendingOriginInventorySuspendsOnlyEnabledHTTPS)$"

# Passed: Gateway 97.834s, provider 46.169s, including existing denial/lifecycle tests.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor

# Passed after the lint-driven helper adjustment: provider 45.335s.
go test -race -count=1 ./pkg/providers/azure/frontdoor

# Passed, including a repeat after the helper adjustment.
go vet ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor

# Initially failed as noted above; passed after the helper adjustment.
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor
```

Changed Go files were formatted with the configured
`hack/tools/bin/goimports-latest -w`. Windows Markdown and whitespace checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-09-0654-https-inventory-suspension.md
git diff --check
```

### Changed files

- `pkg/controllers/hub/gateway/staging.go`: centralized TLS gating and early
  inventory-error suspension, preserving confirmed reference-denial staging.
- `pkg/controllers/hub/gateway/origintls_test.go`: repeated early failures,
  HTTP compatibility with TLS enabled and finalizer-loss protection.
- `pkg/controllers/hub/gateway/reference_withdrawal_test.go`: preserve confirmed
  denial staging when another route's namespace cannot be read.
- `pkg/providers/azure/frontdoor/http_provision.go`: preserve pending inventory
  errors for enabled HTTPS; keep disabled staging and HTTP asynchronous.
- `pkg/providers/azure/frontdoor/https_test.go`: retained Updating origin plus an
  excluded member's stale origin, with enabled/disabled HTTPS and HTTP controls.
- `docs/design/gep-1748-https-origins-proposal.md`: clarify inventory uncertainty
  and asynchronous suspension.
- This breadcrumb: requirements, approvals, reproduction, decisions and checks.

### Publication

- Both remote branch heads and PR #450 were verified at
  `46ee1971b729d216d3d107a227bf40d33abc0b5e` before the approved fold.
- Preserved that head as local backup branch
  `rchinchani/https-origins-before-inventory-suspension-20261209-071108`.
- Folded into refactor commit `8f44f3d057951080dea3b66a709e95ee51d6374c`;
  verified its parent and staged tree before publishing. Both required commit
  trailers remain present.
- Exact-old-head lease pushes to origin and fork succeeded. Local HEAD, both
  remote branch heads and PR #450 matched that commit; the series remained six
  commits above origin/main and the worktree was clean.
- This subsequent breadcrumb-only closure amendment records those observed
  results. It does not change the validated implementation, tests or proposal.

## References

- [Hub-only refactor](2026-12-08-1740-hub-only-origin-tls.md).
- [Default TLS and stable policy API](2026-12-09-0437-default-afd-tls.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
