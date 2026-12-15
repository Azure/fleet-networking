# Retry origin TLS observation failures without withdrawing traffic

## Requirements and approval

- Follow-up to merged PR #450, on `rchinchani/retry-transient-origin-tls-read-errors`.
- Reviewer: temporary Kubernetes reads can reach `suspendUncertainTLS`; temporary
  ARM reads can reach `suspendUnverifiedTLS`. Return reconciliation errors and retry
  until the information needed for a traffic-impacting change can be read.
- User approved the proposed implementation plan on 2026-12-15 UTC.
- Follow-up user request: add brief clarifying comments and split documentation,
  feature/fix, build and test commits where relevant.
- Failed observations must not themselves authorize additional AFD mutations.
  Confirmed unsafe intent still permits guarded withdrawal after successful
  current validation. Preserve ownership, cancellation and indefinite retries.
- Existing traffic can continue during observation outages. Do not publish fresh
  readiness or provision from unverified intent. Reads across Kubernetes and ARM
  are not atomic; later failures cannot undo earlier writes.

## Plan and success criteria

1. [x] Add failing Kubernetes and ARM read-error regression tests, including
   preparation and post-provider validation; retain confirmed-unsafe coverage.
2. [x] Separate failed observations from confirmed unsafe evidence throughout
   affected controller/provider fallback paths, preserving write-error safety.
3. [x] Update the customer failure matrix and proposal to match the new policy.
4. [x] Format changed Go files; pass affected race suites, vet/lint, Markdown
   links and whitespace checks. No live Azure operations.

## Decisions and implementation

- Classify using operation/evidence boundaries, not error-message heuristics.
- Keep original errors visible and the existing indefinite retry rate limiter.
- Controller: early inventory/resolution failures return errors directly.
  Preparation and post-provider suspension now require a confirmed intent-change
  sentinel and successful current intent/ownership revalidation. Withdrawal
  revalidation failures no longer fall back to identity-only HTTPS suspension.
- Provider: an internal wrapping error marks ARM GET/list failures (including
  their context errors), preserving `errors.Is`/`errors.As` and existing messages.
  The deferred HTTPS safety handler returns these errors without another
  suspension. Confirmed mismatches, pending unsafe inventory and ambiguous write
  failures retain their existing handling.
- Preserve the existing suspension metric label for compatibility.
- Added brief comments at non-obvious authorization, intent-recovery, read-budget,
  cleanup blast-radius and regression-fixture boundaries; avoid repeating the
  shared read-error explanation at every SDK call.
- Split into implementation (`fix`), regression (`test`) and documentation
  (`docs`) commits. This corrects existing behavior rather than adding a feature;
  no build/dependency changes warrant a `build` commit.
- Implementation commit: `a5dfa17`
  (`fix(afd): retry TLS read failures without withdrawing traffic`).
- Regression commit: `9b230e1`
  (`test(afd): cover retry-only TLS observation failures`).

### Changed files

- Controller: `staging.go`, `http_provisioning.go`, `origintls_test.go`,
  `retry_test.go` under `pkg/controllers/hub/gateway`.
- Provider: `http_provision.go`, `backend_provision.go`, `provision.go`,
  `route_provision.go`, `inventory.go`, `unsupported_inventory.go`,
  `origin_cleanup.go`, `suspension.go`, `https_test.go` under
  `pkg/providers/azure/frontdoor`.
- Customer howto, HTTPS proposal and this breadcrumb.

## Before and after

- Before: unknown Kubernetes/ARM inventory can trigger endpoint suspension.
- After: failed reads return errors without a new uncertainty-triggered
  suspension; independently confirmed unsafe configuration retains fail-closed
  handling with successful current authorization/ownership reads.

## Validation and risks

- Red baseline: the new early Kubernetes timeout regression attempted withdrawal;
  the ARM read-error regression attempted unexpected fallback profile GETs.
- Focused regression command passed after implementation:

  ```sh
  go test ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor \
    -run "Test(PreparationRead|WithdrawalRevalidation|PostProvider|ChangedTLS|HTTPS|ControllerEarly|GatewayRetries|GatewayIsolated|GatewayWatch|GatewayRead)" \
    -count=1
  ```

- Full affected-package race suites passed, including Gateway envtest:

  ```sh
  assets=$(hack/tools/bin/setup-envtest-release-0.22 use -i -p path 1.35.0)
  KUBEBUILDER_ASSETS="$assets" CGO_ENABLED=1 go test -race \
    ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor -count=1
  ```

- `go vet ./pkg/controllers/hub/gateway ./pkg/providers/azure/frontdoor` passed.
- `hack/tools/bin/golangci-lint-v1.64.7 run ./pkg/controllers/hub/gateway/... ./pkg/providers/azure/frontdoor/...`
  passed.
- Changed Go files formatted with
  `hack/tools/bin/goimports-latest -local go.goms.io/fleet-networking -w`.
- Markdown link checks passed:

  ```powershell
  npx.cmd --no-install markdown-link-check -q -c .github\workflows\markdown.links.config.json docs\howtos\gateway-api-afd-configuration.md docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-15-1748-retry-origin-tls-read-errors.md
  ```

- `git diff --check` passed.
- Coverage includes read failures at enabled inventory, disabled staging,
  origin-add/prune and suspension reads; SDK 403/429/500/504 and transport/context
  failures; preparation/withdrawal/post-provider Kubernetes reads; recovered
  intent; 100 actual failed reconciliations with no withdrawal; retained
  confirmed-policy-change suspension and write-error suspension using a separate
  caller-bounded budget.
- Availability during failed observations means revocations may take effect only
  after reads recover. Offline tests do not establish Azure or traffic behavior.
- Full race suites, vet/lint and link checks above predate only explanatory Go
  comments and commit-packaging notes. After those refinements, the same focused
  regression command passed again. Changed-file `goimports-latest -l` reported no
  formatting changes; breadcrumb Markdown links and `git diff --check` passed.
- No live Azure operations or dependency/API changes. Changes split into local
  conventional commits; no push requested or performed.

## References

- [Prior flag/backoff work](2026-12-14-2023-retire-tls-flag-and-backoff.md)
- [Customer howto](../../../docs/howtos/gateway-api-afd-configuration.md)
- [HTTPS origins proposal](../../../docs/design/gep-1748-https-origins-proposal.md)
