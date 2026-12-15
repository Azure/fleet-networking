# Retire the TLS capability flag and bound outage retries

## Requirements and approval

- Keep HTTPS support unconditional whenever AFD is enabled; preserve HTTP listeners
  and the independent HTTPS E2E proof selector.
- Remove the TLS capability flag, its conditional branches and boolean plumbing,
  chart/script options, obsolete tests and documentation.
- Preserve immediate guarded fail-closed enforcement. Retry unconfirmed
  suspension promptly; use indefinite exponential recovery retries, starting
  around five seconds and capped at thirty minutes, only after isolation is
  established. Keep normal asynchronous progress polling separate.
- Preserve errors, ownership checks, cancellation, watch-driven reconciliation
  and reset after success. Add brief comments at non-obvious boundaries.
- Produce two separate commits, without pushing until requested.

User approval: "go ahead and add brief, clarifying comments wherever applicable"
and clarification: "\" Retire enableOriginTLS\" so this should remove all the if-blocks".
Further clarification: "in the transient case, the retries should really be forever".
Retry caps apply only to intervals; there is no attempt limit or outage deadline.

## Approved plan and success criteria

1. [x] Add regression coverage proving HTTPS requires no capability opt-in and
   HTTP remains supported with the policy API installed.
2. [x] Remove capability configuration and gates across runtime, resolver setup,
   readiness, Helm, E2E scripts and tests; keep protocol-dependent behavior.
3. [x] Update affected operator/design/testing documentation and validate the
   affected Go/envtest, script and Helm suites, analysis, lint and Markdown links.
4. [x] Commit flag retirement separately.
5. [x] Add retry scheduling regressions for immediate enforcement, short
   unconfirmed-enforcement retries, capped isolated recovery retries, success
   reset and prompt watch-triggered work.
6. [x] Implement phase-aware scheduling without hiding errors or weakening
   ownership/cancellation guards; update documentation and focused logs.
7. [x] Run affected checks, inspect the final diff and create the second commit.

## Baseline and decisions

- Baseline: `c59e74eb9d8b2fdccd3516164be9ff7e8abb90d2`; clean worktree.
- Controller-runtime currently retries non-terminal errors indefinitely with
  per-object exponential backoff from 5 ms to 1,000 seconds. Normal graph progress
  independently requeues after 30 seconds with 20% jitter.
- Removing the opt-out intentionally removes HTTP-only installations without a
  BackendTLSPolicy v1 API. AFD-disabled installations remain independent of it.
- Retain protocol checks and per-request HTTP/HTTPS selection; these are not
  capability flags and must not turn HTTP backends into HTTPS.
- A long retry interval must not leave a failed/unconfirmed withdrawal waiting
  thirty minutes. Long recovery backoff is allowed only with established
  isolation, and does not authorize stale provisioning.

## Implementation and validation

### Commit 1: unconditional HTTP/HTTPS support

Committed as `6b1b89a`, independently of the retry changes.

- Removed binary/manager/reconciler options and all capability-conditioned
  resolution, cleanup, indexing, watches, readiness and RBAC. AFD itself remains
  opt-in. Backend selection still follows the listener protocol.
- Policy indexes now belong to shared dependency setup. Gateway authorization
  uses the uncached complete inventory for either protocol, matching the former
  enabled-by-default production path. Unit fixtures now exercise that same path,
  including intent changes between initial resolution and final validation.
- Removed Helm values/argument and the shell capability variable. The independent
  HTTPS proof selector remains; HTTP-only proof still installs/requires policy v1.
- Updated the chart guide, customer howto, proposal, E2E guide and certificate
  runbook. Historical capability names appear only as retirement guidance or
  negative assertions, not live configuration.
- Red/green: the no-opt-in HTTPS listener regression failed before retirement
  (`UnsupportedProtocol`, zero attachments) and passed afterward.
- Passed with cached Kubernetes 1.35.0 envtest assets and `CGO_ENABLED=1`:
  `go test -race -count=1 ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/gateway ./pkg/controllers/hub/httproute`.
  Initial full runs exposed obsolete capability expectations, incomplete fake
  indexes/readers, and cached-only error injection; these were corrected without
  removing withdrawal/ownership assertions.
- Passed: `go test -race -count=1 ./test/scripts` (as part of a combined command).
  Untagged `./test/helm` initially failed because all files require the `helm`
  build tag; corrected `go test -tags=helm ./test/helm` passed.
- Passed: `go test -tags=e2e ./test/e2e -run "^$"` after migrating the remaining
  attachment-resolver call in the offline E2E helper. No Azure tests executed.
- Passed: `go vet ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/gateway ./pkg/controllers/hub/httproute ./test/scripts`.
- Passed configured lint:
  `hack/tools/bin/golangci-lint-v1.64.7 run ./cmd/hub-gateway-controller-manager/... ./pkg/controllers/hub/gatewayresolver/... ./pkg/controllers/hub/gateway/... ./pkg/controllers/hub/httproute/... ./test/scripts/...`.
- Formatted changed Go files with `hack/tools/bin/goimports-latest`.
  `git diff --check` and changed-document link checks passed:
  `npx.cmd --no-install markdown-link-check -q -c .github\workflows\markdown.links.config.json <file>`.
  The first link run found the removed howto anchor; prerequisite guidance and
  the last obsolete compatibility-table row were corrected before rerunning.

### Commit 2: indefinite isolation-aware retries

- Added a per-Gateway controller-runtime rate limiter. Reconcile still returns
  original/joined errors; it does not disguise errors as successful timed requeues.
  There is no attempt ceiling, outage deadline, terminal-error conversion or
  sleeping worker. The existing per-attempt provider budgets are unchanged.
- Unconfirmed isolation backs off from 5 seconds to 30 seconds; fresh observed
  Disabled/Absent permits 5-second exponential recovery backoff capped at
  30 minutes. Both phases continue indefinitely at their caps. Phase changes
  and success reset the streak; controller restarts recreate in-memory counters.
- Evidence comes only from the current attempt's controller suspension, provider
  error-triggered suspension, or post-provider revalidation suspension.
  Pending/failed disable and failed ownership/read checks cannot retain a long
  recovery interval. Caller cancellation also prevents long-backoff selection.
  ARM outages without fresh isolation evidence can remain at the short cap.
- First guarded suspension, authorization, ownership checks and status-conflict
  mutation boundaries remain unchanged. Normal non-error progress retains its
  30-36 second polling. Verbose retry logs include phase evidence and interval.
- Added `gateway/retry.go` and `gateway/retry_test.go`; updated controller
  registration/reconcile and post-provider suspension evidence propagation.
  Extended existing post-provider tests, customer howto and proposal.
- Red: new retry regressions initially failed to compile because the limiter
  and reconciliation integration did not exist. Green: focused race tests cover
  immediate suspension, pending/failed/unknown states, Disabled/Absent recovery
  from both controller and provider, lost fresh evidence, phase reset and success.
  The cap regression schedules 100 recovery attempts, including many at the cap.
- A real unmanaged controller with the default priority queue schedules a
  30-minute error retry, processes a fresh watch event immediately, resets the
  streak after success and shuts down on cancellation.
- Passed:
  `CGO_ENABLED=1 go test -race -count=1 ./pkg/controllers/hub/gateway -run "TestGatewayRetriesRequireFreshIsolation|TestGatewayIsolatedRetryCapAndReset|TestGatewayWatchInterruptsLongRecoveryBackoff|TestPostProviderReadFailureSuspendsOnlyOwnedHTTPS"`.
- Passed mocked provider contracts:
  `CGO_ENABLED=1 go test -race -count=1 ./pkg/providers/azure/frontdoor -run "TLS|HTTPS|Suspend|HTTPPreview"`.
- Passed final complete manager/Gateway race suites with cached Kubernetes
  1.35.0 envtest assets:
  `CGO_ENABLED=1 go test -race -count=1 ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gateway`.
- Passed:
  `go vet ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gateway`
  and `hack/tools/bin/golangci-lint-v1.64.7 run ./cmd/hub-gateway-controller-manager/... ./pkg/controllers/hub/gateway/...`.
- Formatted changed Go files with the configured goimports. Customer howto,
  proposal and breadcrumb link checks passed using the command above;
  final diff/whitespace checks passed.

No live Azure operations were performed. Offline tests establish retry and SDK
contracts, not Azure availability, edge propagation or live traffic enforcement.
Neither new commit is pushed; pushing remains a separate user action.

## Related work

- `2026-12-11-0014-remove-origin-tls-crd-preflight.md`
- `2026-12-11-0527-shared-https-detection.md`
- `docs/howtos/gateway-api-afd-configuration.md`
- `docs/design/gep-1748-https-origins-proposal.md`
