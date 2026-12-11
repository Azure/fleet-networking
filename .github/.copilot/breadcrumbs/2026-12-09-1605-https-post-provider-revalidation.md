# Suspend HTTPS after failed post-provider revalidation

## Requirements and approval

- User approved reproducing and fixing policy/export read failures after the
  provider returns Programmed, preserving original errors and ownership guards.
- External suspension must run outside status conflict retries; a failed status
  patch must not suppress the safety attempt.
- Add focused regressions, run affected checks, and fold/publish to PR #450.
- User requested brief clarifying comments where applicable in this refactor
  commit. No live Azure operations are approved.

## Plan and success criteria

1. [x] Reproduce failed post-provider policy/export reads, including status
   retry and ownership-loss controls, against an already-ready HTTPS Gateway.
2. [x] Route final post-provider evaluation failures through guarded TLS
   uncertainty suspension outside the retry callback. Keep HTTP behavior and
   current ownership authorization unchanged.
3. [x] Run focused tests, affected Gateway race/envtest, vet, configured lint,
   changed-document link checks and whitespace checks.
4. [x] Back up the current head, fold into the refactor, lease-push both remotes
   and verify PR #450, unchanged earlier commits and clean local state.

## Evidence and decisions

- `applyHTTPPreviewStatus` clears readiness and returns a failed uncached
  `currentProvisioningIntent` read. `Reconcile` joins that error after status
  retries, but currently never invokes TLS uncertainty suspension there.
- Post-provider status evaluation also resolves intent before calling that
  helper; read failures in either evaluation pass must not bypass suspension.
- Retain the existing retry semantics: a later successful retry that fully
  revalidates readiness does not require suspension. Final failed evaluation
  must preserve its error even when suspension or status persistence fails.
- Reuse `suspendUncertainTLS`: trusted hub identity, current Gateway UID and
  generation, Fleet class and cleanup finalizer remain mandatory. No new
  provisioning or ownership/adoption authority is introduced.

## Implementation and validation

- Regression run against unchanged production reproduced seven failures: policy
  and export readiness reads, the first status-resolution read, repeated reads
  across a status conflict, denied status persistence, missing ownership-error
  propagation after generation change, and denied suspension never attempted.
- Existing HTTP, finalizer-loss and successful-retry behavior passed as controls.
  A recovered retry makes four dependency reads but only one patch attempt:
  revalidated ready status equals the previously persisted status.
- `Reconcile` now attempts uncertainty suspension after the status retry loop
  when a successfully Programmed provider result has a final evaluation error.
  A brief comment explains the ordering. The original error remains joined with
  guard/enforcement errors, even when status persistence fails.
- `suspendPostProvisioningTLS` keeps the eligibility gate with the HTTP helpers
  and delegates existing ownership/HTTPS authorization to `suspendUncertainTLS`.
  Earlier-stage failures do not repeat their existing suspension attempt.
- Ten regression cases cover both post-provider read passes, policy/export
  failures, status conflicts, denied status persistence, HTTP, finalizer loss,
  changed generation, denied suspension and recovered retry. The status-patch
  interceptor rejects external suspension inside the retry callback.
- Denied status persistence necessarily retains old API readiness; it no longer
  prevents the independent safety attempt. Suspension remains asynchronous and
  does not prove instantaneous traffic cessation.
- Focused safety suites passed (0.602s). Full Gateway race/envtest passed
  (103.552s), followed by successful vet and configured lint.
- Initial configured lint rejected complexity in the driver and new test and
  newly repeated test strings. A small production eligibility helper and focused
  test helpers/typed flags resolved these without suppressions or changes to
  previous tests. Final lint passed.
- Generated fixture clients and a fake provider were used; no live Azure E2E,
  real secret download, resource mutation or pipeline restart ran.
- Changed-document Markdown links and whitespace checks passed. Implementation
  publication and remote/PR verification completed.

### Exact checks and results

The following ran through WSL from the repository root:

```sh
# Failed against unchanged production; covered by passing suites below after the fix.
go test -count=1 ./pkg/controllers/hub/gateway -run "^TestPostProviderReadFailureSuspendsOnlyOwnedHTTPS$"

# Passed after the fix.
go test -count=1 ./pkg/controllers/hub/gateway -run "^Test(PostProviderReadFailureSuspendsOnlyOwnedHTTPS|PreparationReadFailureSuspendsOnlyOwnedHTTPS|WithdrawalRevalidationFailureSuspendsOnlyOwnedHTTPS|HTTPControllerFailureClearsReadiness)$"

# Passed, including standard-CRD envtest.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway
go vet ./pkg/controllers/hub/gateway
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway
```

Changed Go files were formatted with the configured
`hack/tools/bin/goimports-latest -w`.

The following Windows checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-09-1605-https-post-provider-revalidation.md
git diff --check
```

### Changed files

- `pkg/controllers/hub/gateway/controller.go`: one post-retry safety attempt.
- `pkg/controllers/hub/gateway/http_provisioning.go`: eligible-result gate.
- `pkg/controllers/hub/gateway/origintls_test.go`: regression matrix and controls.
- `docs/design/gep-1748-https-origins-proposal.md`: post-provider safety behavior.
- This breadcrumb: requirements, approvals, decisions, checks and publication.

## Publication

Starting head: `2f86d98ad9d7b44c5b4b4af61bc05099e7857bf4`.
Refactor parent: `f5808017808f7c7b6797302eb88aae143a10f4f1`.

The tested implementation was folded and published as
`e3c1887c5075bebe8ef7505c6ac5414ed2f5d726`. Local HEAD, origin, fork and PR #450
were verified to agree; the branch still contains six commits above origin/main,
the refactor parent is unchanged, required trailers remain, and the worktree
was clean.

Pre-fold backup:
`rchinchani/https-origins-before-post-provider-20261209-162133`.
This publication closure is a documentation-only amendment; the tested Go
implementation is unchanged. Review threads remain untouched.

## References

- [Prior withdrawal revalidation fix](2026-12-09-0811-https-withdrawal-revalidation.md).
- [HTTPS origins contract](../../../docs/design/gep-1748-https-origins-proposal.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
