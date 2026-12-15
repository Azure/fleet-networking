# Suspend HTTPS after preparation revalidation failures

## Requirements and approval

- Review finding: initial resolution can succeed, then policy/export reads in
  `prepareProvisioning` fail before the provider is called. The preparation error
  branch bypasses TLS uncertainty suspension.
- User approved reproducing and fixing this gap, preserving current
  ownership/finalizer guards and the existing staging result when suspension is
  inapplicable, validating the change and folding it into the refactor commit.
- Surface both preparation and enforcement errors. Preserve HTTP and disabled
  graph-only behavior. No live Azure operations are approved.

## Plan and success criteria

1. [x] Reproduce failures in both preparation revalidation passes after initial
   resolution succeeds, with policy/export reads and guard/fallback controls.
2. [x] Attempt existing guarded HTTPS uncertainty suspension on preparation
   errors; return original staging with visible errors if no suspension applies.
3. [x] Run affected tests, Gateway race/envtest, vet, configured lint, Markdown
   links and whitespace checks.
4. [x] Back up history, fold into the refactor, lease-push both remotes and verify
   PR #450, unchanged earlier commits and clean local state.

## Decisions and before/after

- Before: preparation errors return a model-shaped staging result and error, but
  never reach `suspendUncertainTLS` or provider reconciliation. An enabled HTTPS
  endpoint can retain stale intent.
- After: use the same uncertainty suspension path as initial resolution
  failures. Its current UID/generation, class controller, hub identity and
  finalizer checks remain mandatory.
- If suspension is inapplicable or ownership cannot be revalidated, preserve
  original staging and surface the returned errors; do not authorize provisioning.
- Accepted suspension is asynchronous, not evidence that edge traffic ceased.
  No member heartbeat or freshness timeout is introduced.

## Implementation and validation

- Reproduced all four late-read gaps: policy and export inventory reads during
  either the first or final preparation revalidation left withdrawals at zero.
  Initial resolution had succeeded and the provider was not called again.
- HTTP, graph-only and lost-finalizer fallback controls passed before the fix.
  Denied-enforcement and generation-change cases additionally verify that new
  safety-attempt errors remain visible alongside the preparation failure.
- Preparation errors now call the existing guarded TLS uncertainty helper.
  Applicable suspension returns its result; otherwise original staging is
  retained with the helper's returned error, including joined guard errors.
- Focused nine-case regression matrix failed before the production change and
  passed afterward (0.210s).
- Initial configured lint rejected test-function complexity (36 > 30). Simplified
  dependency-type selection and extracted the staging-preservation assertion;
  no production abstraction or lint suppression was introduced.
- Gateway vet, configured lint and full race suite including standard-CRD
  envtest passed; the race suite completed in 96.851s. Markdown links and
  whitespace checks passed.
- No live Azure operations ran. Tests verify guarded calls and error propagation,
  not real Azure authorization, provisioning or immediate traffic cessation.

### Exact checks and results

The following ran through WSL from the repository root:

```sh
# Failed before the fix; passed afterward.
go test -count=1 ./pkg/controllers/hub/gateway -run "^TestPreparationReadFailureSuspendsOnlyOwnedHTTPS$"

# Passed; repeated after test assertion simplification.
go vet ./pkg/controllers/hub/gateway

# Initially rejected test complexity; passed after simplification.
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway

# Passed, including the final regression matrix and existing ownership suites.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway
```

Changed Go files were formatted with the configured
`hack/tools/bin/goimports-latest -w`. Windows checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-09-0748-https-preparation-revalidation.md
git diff --check
```

### Publication

- Local HEAD, origin, fork and PR #450 were verified at
  `4cec272d2f27c9b846a0fe393af5a9b526fbe582` before the approved fold.
- Preserved that commit in backup branch
  `rchinchani/https-origins-before-preparation-revalidation-20261209-075949`.
- Folded into refactor commit `91e3cd1ae522d66bf17ce3c1d49db5fe86682262`,
  retaining the staged tree, earlier parent and required trailers.
- Exact-old-head lease pushes succeeded for origin and fork. Both remote heads,
  local HEAD and PR #450 matched; the series remained six commits above
  origin/main and the worktree was clean.
- This subsequent breadcrumb-only closure amendment records the verified
  publication without changing the validated implementation, tests or proposal.

### Changed files

- `pkg/controllers/hub/gateway/staging.go`: route preparation errors through
  guarded TLS suspension, preserving staging fallback.
- `pkg/controllers/hub/gateway/origintls_test.go`: both revalidation passes,
  policy/export reads, HTTP/graph-only/finalizer/generation controls and denied
  enforcement error propagation.
- `docs/design/gep-1748-https-origins-proposal.md`: document preparation-time
  revalidation as another HTTPS isolation boundary.
- This breadcrumb: requirements, approval, decisions, checks and publication.

## References

- [Earlier inventory suspension fixes](2026-12-09-0654-https-inventory-suspension.md).
- [Pending roots and cleanup fixes](2026-12-09-0722-https-pending-roots-cleanup.md).
- [HTTPS origins contract](../../../docs/design/gep-1748-https-origins-proposal.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
