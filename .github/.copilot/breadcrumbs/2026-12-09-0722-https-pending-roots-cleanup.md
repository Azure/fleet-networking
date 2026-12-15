# Preserve HTTPS isolation during pending roots and cleanup

## Requirements and approvals

- User supplied two further review findings and asked whether they are valid.
  Inspection confirms owned-but-unready profiles and busy stale-origin cleanup
  can each return nil error without isolating an existing enabled HTTPS endpoint.
- User explicitly approved fixing the pending-profile gap, then approved
  including pending stale-origin cleanup in the same work.
- Preserve ownership checks, HTTP behavior, safely disabled staging and
  asynchronous fresh provisioning. Do not equate DELETE submission or a busy
  origin with verified absence.
- Fold verified fixes into the existing hub-only refactor commit and publish
  with exact-head leases. No live Azure operations are approved.

## Plan and success criteria

1. [x] Add regressions and reproduce pending-profile and listed/fresh-GET busy
   stale-origin bypasses.
2. [x] Distinguish an observed owned-but-unready profile from absent roots;
   attempt guarded HTTPS suspension without blocking fresh or disabled staging.
3. [x] Report cleanup blocked by an ARM operation and isolate enabled HTTPS;
   preserve asynchronous HTTP and disabled cleanup.
4. [x] Run affected package race tests, vet, configured lint, Markdown links
   and whitespace checks; update the implemented contract.
5. [x] Back up history, fold into the refactor commit, publish both remotes and
   verify PR #450, unchanged earlier commits and clean local state.

## Decisions and before/after

- Before: `observeRoots` discards an owned unready profile and returns the same
  absence-shaped result as HTTP 404. Subsequent staging returns profile-pending
  with nil error and never checks whether an endpoint is still enabled.
- Before: busy stale origins in inventory or a fresh GET return `ctx.Err()`,
  normally nil, without deleting. The enabled HTTPS caller returns Pending
  with nil error, bypassing deferred safety suspension.
- Preserve profile readiness as a gate for ordinary child configuration.
  Suspension separately verifies ownership and can inspect an existing endpoint
  even while its profile is unready.
- No member freshness deadline or heartbeat is introduced. These are explicit
  unverified Azure configuration/isolation states, not member-controller age.
- An accepted suspension request is asynchronous, not proof traffic has stopped.
  Pending endpoint operations and ARM enforcement errors remain observable.

## Implementation and validation

- Reproduced the pending-profile gap: enabled HTTPS returned Staging,
  ProfilePending and nil error, consuming only two reads and never inspecting
  or suspending the endpoint.
- Reproduced all six enabled HTTPS cleanup cases: Creating, Updating and
  Deleting observed either in inventory or first in a fresh GET each returned
  Pending with nil error and no suspension. All HTTP and disabled cleanup
  controls passed before the fix.
- Initial test authoring had misplaced declarations caught by goimports;
  corrected placement before running the red regressions.
- Retained the ownership-verified unready profile in `observeRoots` while keeping
  its false readiness result. Ordinary child provisioning remains gated.
- Added a root-pending reconciliation path that uses existing guarded endpoint
  suspension. Absent or observed Disabled endpoints return asynchronous Pending
  with no writes; a genuinely absent profile still follows normal creation.
- Cleanup now separately reports whether another ARM operation blocked deletion.
  Enabled HTTPS preserves an inventory-pending error, triggering existing
  separately bounded deferred suspension. HTTP and disabled callers retain their
  previous asynchronous behavior; identity, configuration and error checks remain.
- Focused regression matrix passed after these changes (0.102s). Full affected
  race suites passed: Gateway 102.600s, provider 48.737s, including Gateway envtest
  and existing root/cleanup/suspension/withdrawal suites. Vet and configured lint
  passed without suppressions. Markdown links and whitespace checks passed.
- No live operations ran. Mocked ARM request sequences prove guarded calls and
  error propagation, not enforcement timing, Azure permissions or edge delivery.

### Exact checks and results

The following ran through WSL from the repository root:

```sh
# Failed before production changes; passed after them.
go test -count=1 ./pkg/providers/azure/frontdoor -run "^Test(PendingProfileChecksHTTPSIsolation|BusyStaleOriginSuspendsOnlyEnabledHTTPS)$"

# Passed, including existing behavior and standard-CRD Gateway envtest.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor

# Passed.
go vet ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor
```

Changed Go files were formatted using the configured
`hack/tools/bin/goimports-latest -w`. Windows checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-09-0722-https-pending-roots-cleanup.md
git diff --check
```

### Publication

- Local HEAD, origin, fork and PR #450 were verified at
  `0e6d3bf18d9ead9157c3cfcc4c3951f60814ef15` before the approved fold.
- Preserved that commit in backup branch
  `rchinchani/https-origins-before-pending-roots-cleanup-20261209-073651`.
- Folded into refactor commit `d2c8b88896533b303f8ca0031e51f1bc8755e68d`,
  retaining the staged tree, earlier parent and required trailers.
- Exact-old-head lease pushes succeeded for origin and fork. Both remote heads,
  local HEAD and PR #450 matched; the series remained six commits above
  origin/main and the worktree was clean.
- This subsequent breadcrumb-only closure amendment records the verified
  publication. The validated implementation, tests and proposal are unchanged.

### Changed files

- `pkg/providers/azure/frontdoor/backend_provision.go`: retain owned unready
  profile evidence without authorizing ordinary child access.
- `pkg/providers/azure/frontdoor/http_provision.go`: pending-root safety checks
  and enabled HTTPS suspension when stale cleanup is blocked.
- `pkg/providers/azure/frontdoor/origin_cleanup.go`: explicit blocked-operation
  result, including the fresh-GET path; existing disabled wrapper preserved.
- `pkg/providers/azure/frontdoor/https_test.go`: pending-profile controls and
  listed/fresh-GET Creating/Updating/Deleting cleanup regressions.
- `docs/design/gep-1748-https-origins-proposal.md`: clarify pending-root and
  pending-cleanup isolation behavior.
- This breadcrumb: requirements, approvals, decisions, checks and publication.

## References

- [Prior inventory suspension fixes](2026-12-09-0654-https-inventory-suspension.md).
- [HTTPS origins contract](../../../docs/design/gep-1748-https-origins-proposal.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
