# E2E cleanup review follow-up

## Requirements and user input

Fix the three Copilot review findings on PR #460: fail closed on peering
read/validation errors, allow enough cancellation time for logs and cleanup,
and prevent shared-group role assignments from being orphaned by interrupted
AKS cleanup. The user approved this plan and requested a PR update. Do not run
live Azure E2E or cleanup without separate approval.
The user later requested removing the new peering and kubelet cleanup tests.

Prior work: [shared E2E resource group](./2026-11-24-1842-shared-e2e-resource-group.md).

## Plan and success criteria

1. [x] Add focused offline regressions for peering failures and interruption-safe role cleanup.
2. [x] Fix peering validation, cancellation budget, and role cleanup ordering without removing permissions needed for AKS teardown.
3. [x] Run targeted offline tests and syntax checks; record limitations.
4. [x] Commit and push the PR branch.

## Before

Peering validation in command substitution may return unverified IDs; the job
cancellation allowance is shorter than its log and cleanup steps; shared-group
role assignments may outlive AKS identities if cleanup is interrupted.

## Implementation

- Peering reads and validation explicitly return failure even in command
  substitutions. The existing `jq` predicate accepts valid peerings.
- Verified kubelet grants on the shared group and its resources are removed
  before AKS deletion, after controller profiles are removed. Control-plane
  grants remain until after AKS teardown.
- Cancellation allows 110 minutes for the two five-minute log steps and the
  90-minute cleanup step, with ten minutes of headroom.
- Updated the cleanup guide. Command-mock regressions reproduced both original
  failures before the fixes, then were removed at the user's request.

## Validation and remaining risks

- `GOTOOLCHAIN=go1.26.10 go test -count=1 ./test/scripts` and
  `GOTOOLCHAIN=go1.26.10 go vet ./test/scripts` passed.
- Bash syntax, `git diff --check`, and a YAML check confirming that the
  cancellation budget covers the three always-run steps passed.
- Removed mock tests had covered valid and unowned peerings, Azure read errors,
  role deletion failure, cluster deletion failure, and retry after grant removal.
  These regressions are no longer retained.
- No live Azure operations were run. Control-plane grants are intentionally
  retained through AKS deletion; an interruption after identity removal could
  still leave such grants if Azure does not remove them automatically.
- Pushed the implementation and checks to PR #460.
