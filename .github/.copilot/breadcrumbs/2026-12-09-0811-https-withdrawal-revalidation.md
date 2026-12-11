# Suspend HTTPS after withdrawal revalidation failures

## Requirements and approval

- Review finding: after initial resolution returns no model, uncached
  revalidation in `unprogrammableOwner` can fail. The caller returns without
  attempting guarded HTTPS uncertainty suspension.
- User approved reproducing and fixing this sibling withdrawal-revalidation gap,
  preserving original errors, HTTP behavior and current ownership/finalizer
  checks, validating it and folding it into the existing refactor commit.
- No live Azure operations are approved.

## Plan and success criteria

1. [x] Reproduce revoked-policy plus late policy/export read failures with
   HTTP, finalizer, generation and denied-enforcement controls.
2. [x] Route withdrawal revalidation errors through guarded TLS uncertainty
   suspension and retain original staging when suspension is inapplicable.
3. [x] Run affected tests, Gateway race/envtest, vet, configured lint, Markdown
   links and whitespace checks; update the implemented contract.
4. [x] Back up history, fold into the refactor, lease-push both remotes and verify
   PR #450, unchanged earlier commits and clean local state.

## Decisions and before/after

- Before: revoked policy produces no initial model; a later policy/export read
  failure prevents withdrawal without reaching TLS uncertainty handling.
- After: the existing uncertainty helper rechecks current identity,
  generation, hub identity, class controller and finalizer before suspension.
  Withdrawal and enforcement/guard errors remain visible.
- HTTP continues to require affirmative withdrawal revalidation; its ambiguous
  reads do not authorize mutation. Inapplicable TLS handling retains staging.
- Suspension remains asynchronous and is not proof of traffic cessation.
  No member heartbeat or freshness timeout is introduced.

## Implementation and validation

- Reproduced both revoked-policy cases: the initial resolution returned no model,
  the later policy/export read failed, and enabled HTTPS withdrawal calls stayed
  at zero. The provider was not called for further provisioning.
- HTTP read-failure and lost-finalizer controls passed before the fix. Changed
  generation and denied enforcement additionally test joined safety-attempt
  errors rather than losing them behind the original read error.
- Withdrawal revalidation errors now use the same guarded uncertainty helper.
  If it returns no suspension staging, original invalid staging is retained with
  the returned error. No ownership check or HTTP mutation rule was relaxed.
- The full-Reconcile six-case regression matrix failed before the production
  change and passed afterward (0.205s), including cleared Gateway/listener
  readiness and addresses after failure. Later status reads can recover; they
  still cannot restore readiness without a verified enabled graph.
- Affected vet, configured lint and full Gateway race/envtest passed; the race
  suite completed in 100.685s. Markdown links and whitespace checks passed.
- No live operations ran. Tests verify guarded calls and surfaced errors, not
  real Azure permissions, provisioning or instantaneous edge traffic cessation.

### Exact checks and results

The following ran through WSL from the repository root:

```sh
# Failed before the fix; passed afterward.
go test -count=1 ./pkg/controllers/hub/gateway -run "^TestWithdrawalRevalidationFailureSuspendsOnlyOwnedHTTPS$"

# Passed.
go vet ./pkg/controllers/hub/gateway
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway

# Passed, including standard-CRD envtest and existing withdrawal/ownership tests.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway
```

Changed Go files were formatted with the configured
`hack/tools/bin/goimports-latest -w`. Windows checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-09-0811-https-withdrawal-revalidation.md
git diff --check
```

### Publication

- Local HEAD, origin, fork and PR #450 were verified at
  `ad221daac2640c912c76573a13e17f62575f597e` before the approved fold.
- Preserved that commit in backup branch
  `rchinchani/https-origins-before-withdrawal-revalidation-20261209-081822`.
- Folded into refactor commit `9428fc190b63923bd333d28abb8504cac85594c7`,
  retaining the staged tree, earlier parent and required trailers.
- Exact-old-head lease pushes succeeded for origin and fork. Both remote heads,
  local HEAD and PR #450 matched; the series remained six commits above
  origin/main and the worktree was clean.
- This subsequent breadcrumb-only closure amendment records the verified
  publication without changing the validated implementation, tests or proposal.

### Changed files

- `pkg/controllers/hub/gateway/http_provisioning.go`: route failed withdrawal
  revalidation through guarded HTTPS uncertainty suspension with staging fallback.
- `pkg/controllers/hub/gateway/origintls_test.go`: revoked-policy/late-read
  regressions and HTTP, finalizer, generation, error and readiness controls.
- `docs/design/gep-1748-https-origins-proposal.md`: clarify withdrawal-time
  revalidation as another HTTPS isolation boundary.
- This breadcrumb: requirements, approval, decisions, checks and publication.

## References

- [Preparation revalidation fix](2026-12-09-0748-https-preparation-revalidation.md).
- [Earlier inventory suspension fixes](2026-12-09-0654-https-inventory-suspension.md).
- [HTTPS origins contract](../../../docs/design/gep-1748-https-origins-proposal.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
