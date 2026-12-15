# Bound HTTPS test cancellation and degraded status messages

## Requirements and approvals

- User approved fixing delayed TERM handling in the certificate/test wrapper:
  stop its test process tree, wait before certificate cleanup, preserve signal
  exit codes and bound shutdown even if a process ignores cancellation.
- User approved also fixing unbounded excluded-origin condition messages:
  retain excluded totals, sample details and enforce a whole-message budget
  across multiple backends, not only a per-backend sample limit.
- Validate locally with mocked Azure access, fold both fixes into the existing
  refactor commit and publish with exact-head leases. No live Azure operations
  or real certificate download are approved.

## Plan and success criteria

1. [x] Reproduce cancellation with a surviving child and oversized status
   messages with large excluded-member lists/multiple backends.
2. [x] Isolate the test process group, forward INT/TERM, allow bounded graceful
   shutdown and wait before deleting generated certificate files.
3. [x] Bound complete degraded status messages, preserving aggregate counts,
   sampled member details and explicit omission diagnostics.
4. [x] Run affected tests, Gateway race/envtest, vet, configured lint, Bash
   syntax/shellcheck, Markdown links and whitespace checks.
5. [x] Back up history, fold into the refactor, lease-push both remotes and verify
   PR #450, unchanged earlier commits and clean local state.

## Decisions and before/after

- Before: Bash defers the wrapper's trap during foreground `make`; the test tree
  receives no forwarded signal and downloaded keys can remain until it finishes.
- After: cancellation reaches only the wrapper's isolated test process
  group. The wrapper waits for termination before its existing named-file cleanup.
  Early signals and launch races must not strand a newly started child.
- Before: formatting the full excluded-origin slice can exceed the pinned
  Gateway API v1.4.0 CRD's 32,768-character condition-message limit, preventing
  Gateway/listener status persistence.
- After: unique backend counts and excluded binding totals remain
  visible even when detail is omitted. A single shared message budget applies.
- Aggregate exclusions are member/backend bindings, not globally distinct
  clusters: the same excluded cluster can affect multiple logical backends.
- Disposable-agent cleanup still owns abrupt agent loss/SIGKILL of the wrapper.

## Implementation and validation

- Cancellation regression reproduced the foreground-wait gap: after TERM to only
  the wrapper PID, the child kept running and the wrapper exceeded an eight-second
  cancellation deadline. Test teardown killed only captured disposable fixture
  PIDs; no real certificate or Azure access was used.
- Tests now launch asynchronously with Bash job control for a separate process
  group and default INT handling, then disable monitor mode again. Signals in
  the launch/$! capture window are queued rather than stranding the new child.
- INT/TERM forwards to the isolated group, allows five seconds for graceful
  shutdown, escalates to KILL if needed and waits before existing named-file
  cleanup. Exit statuses 130/143 and original normal/test-failure codes remain.
- New cancellation regressions cover TERM, INT and a stubborn parent. Its child
  remains alive during signal handling, verifies the key still exists before
  exiting, and confirms the forwarded signal. Captured descendants must no longer
  be running before the test passes. Existing download/failure/permission/log
  controls and Bash syntax/shellcheck passed (selected script tests: 7.490s).
- Extracted the old readiness formatter unchanged before adding regressions.
  One healthy origin plus 500 valid 50-character excluded cluster IDs passed
  capacity preflight but produced a 39,269-byte condition. A 64-backend formatter
  stress case produced 2,511,570 bytes; repeated references still produced 39,269.
  The multi-backend case is formatter stress, not Azure capacity validation.
- The formatter now counts unique logical backends and all excluded bindings
  before emitting at most five member details per backend. A shared 32,768-byte
  budget reserves an omission suffix, so totals survive omitted backend details
  and complete strings are retained without splitting UTF-8.
- Message regressions passed (0.139s); affected package vet and configured lint
  passed. Full affected race suites passed: Gateway/envtest 132.099s, mocked script
  package 17.053s. Bash syntax, shellcheck, Markdown links and whitespace passed.
- All certificates were generated disposable unit fixtures, and Azure commands
  were mocked. No live certificate acquisition, Azure E2E or pipeline restart ran.
  Cancellation guarantees concern the inherited local test process group, not
  independently daemonized processes or remote Kubernetes/Azure resources.

### Exact checks and results

The following ran through WSL from the repository root:

```sh
# Failed before the fix: the child kept running after wrapper-only TERM.
go test -count=1 ./test/scripts -run "^TestHTTPSSecretCancellationStopsProcessTreeBeforeCleanup/TERM/stubborn=false$"

# Passed after the fix, including existing normal/failure/cleanup cases.
go test -count=1 ./test/scripts -run "^TestHTTPSSecret(DownloadAndCleanup|CancellationStopsProcessTreeBeforeCleanup|DownloadRejectsArtifactOrCheckoutStaging)$"

# Failed with the extracted unchanged formatter; passed after bounding details.
go test -count=1 ./pkg/controllers/hub/gateway -run "^TestHTTPSReadyMessageBoundsExcludedDetailsAndRetainsTotals$"

# Passed.
go vet ./pkg/controllers/hub/gateway ./test/scripts
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway ./test/scripts

# Passed, including standard-CRD Gateway envtest and all mocked script tests.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway ./test/scripts
bash -n test/scripts/origin-tls-e2e.sh
shellcheck test/scripts/origin-tls-e2e.sh
```

Changed Go files were formatted using the configured
`hack/tools/bin/goimports-latest -w`. Windows checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md test\README.md .github\.copilot\breadcrumbs\2026-12-09-0832-https-cancellation-status-bounds.md
git diff --check
```

### Publication

Local HEAD, origin, fork and PR #450 were verified at
`80b1b67d334e3bf68855c1b95b272a4a6d381789` before the approved fold.
The tested implementation was folded and published as
`da14d188d3cfebe91f7f119347dae9af1d0dce83`, verified on both remotes and PR #450,
with six commits above origin/main and a clean worktree. The refactor parent
remained `f5808017808f7c7b6797302eb88aae143a10f4f1`.

The pre-fold head is preserved in local branch
`rchinchani/https-origins-before-cancellation-status-bounds-20261209-155617`.
This closure record is a documentation-only amendment; the tested implementation
is unchanged. No review threads were resolved and no live pipeline was restarted.

### Changed files

- `test/scripts/origin-tls-e2e.sh`: asynchronous isolated test group, cancellation
  forwarding, bounded escalation, launch-race handling and wait-before-cleanup.
- `test/scripts/origin_tls_secret_test.go`: descendant-aware TERM/INT and stubborn
  process cancellation with disposable keys and mocked Azure commands.
- `pkg/controllers/hub/gateway/http_provisioning.go`: bounded degradation formatter
  with aggregate counts, deduplication, member samples and backend omissions.
- `pkg/controllers/hub/gateway/http_provisioning_test.go`: large exclusion list,
  whole-message multi-backend budget and duplicate-reference regressions.
- `test/README.md`: cancellation guarantees and abrupt-agent-loss limitation.
- `docs/design/gep-1748-https-origins-proposal.md`: bounded degradation diagnostics.
- This breadcrumb: requirements, approvals, decisions, checks and publication.

## References

- [HTTPS origins contract](../../../docs/design/gep-1748-https-origins-proposal.md).
- [E2E test guide](../../../test/README.md).
- [Prior withdrawal revalidation fix](2026-12-09-0811-https-withdrawal-revalidation.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
