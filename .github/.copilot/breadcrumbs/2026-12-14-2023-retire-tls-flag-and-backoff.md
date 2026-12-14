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

## Approved plan and success criteria

1. [x] Add regression coverage proving HTTPS requires no capability opt-in and
   HTTP remains supported with the policy API installed.
2. [x] Remove capability configuration and gates across runtime, resolver setup,
   readiness, Helm, E2E scripts and tests; keep protocol-dependent behavior.
3. [x] Update affected operator/design/testing documentation and validate the
   affected Go/envtest, script and Helm suites, analysis, lint and Markdown links.
4. [x] Commit flag retirement separately.
5. [ ] Add retry scheduling regressions for immediate enforcement, short
   unconfirmed-enforcement retries, capped isolated recovery retries, success
   reset and prompt watch-triggered work.
6. [ ] Implement phase-aware scheduling without hiding errors or weakening
   ownership/cancellation guards; update documentation and focused logs.
7. [ ] Run affected checks, inspect the final diff and create the second commit.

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

Retry scheduling remains pending for the second commit. No live Azure operations
are approved or needed; offline checks do not establish end-to-end availability.

## Related work

- `2026-12-11-0014-remove-origin-tls-crd-preflight.md`
- `2026-12-11-0527-shared-https-detection.md`
- `docs/howtos/gateway-api-afd-configuration.md`
- `docs/design/gep-1748-https-origins-proposal.md`
