# Detect post-provider HTTPS intent revocation

## Requirements and approval

- User approved fixing missing or changed HTTPS models after a successfully
  Programmed provider result, with deletion/update regressions and existing
  UID/generation and ownership guards preserved.
- Reuse the outside-status-retry suspension path and retain original/enforcement
  errors. Include brief clarifying comments where applicable.
- Fold/publish the tested fix and the pending dependency-baseline documentation
  correction into the existing refactor commit. No live Azure work is approved.

## Plan and success criteria

1. [x] Reproduce policy deletion and valid policy update after provider completion
   but before status evaluation; cover retries, denied enforcement/status writes
   and ownership guards.
2. [x] Surface missing/changed same-generation HTTPS intent as
   `errProvisioningIntentChanged`, preserving non-HTTPS, pending/failed provider
   and different Gateway identity/generation behavior.
3. [x] Run focused tests, Gateway race/envtest, vet, configured lint, changed-doc
   link checks and whitespace checks.
4. [x] Back up history, fold, lease-push both remotes and verify PR #450, unchanged
   earlier commits and clean local state.

## Evidence and decisions

- `resolveGateway` can represent a missing policy as `(nil, nil)` with non-ready
  status. `applyHTTPPreviewStatus` currently treats both missing and changed
  models as a harmless unmatched result and returns `(false, nil)`.
- That skips `currentProvisioningIntent`, which would otherwise detect intent
  changes; the outside-retry safety handler consequently receives no error.
- Only a successfully Programmed HTTPS result for the same Gateway UID/generation
  gains the new error. Guarded suspension remains separately authorized through
  current hub identity, class controller and cleanup finalizer.
- Dependency documentation was checked against `go.mod`: Kubernetes `v0.35.8`,
  controller-runtime `v0.23.3`, Gateway API `v1.4.0`. The obsolete deferral of
  Gateway API `v1.3.0` and later is removed; no dependencies are changed.

## Implementation and validation

- Tests reproduce six failures against unchanged production: deletion, valid
  policy update, status conflict, denied status persistence, finalizer loss and
  denied suspension all fail to surface the intent-change error. The different
  generation case and all six unrelated-result controls pass.
- Mutation is injected at the first policy read after the second provider call
  returns, starting from an already-ready HTTPS Gateway. The fake provider still
  reports Programmed for its old graph; no real Azure work is involved.
- `applyHTTPPreviewStatus` now separates Gateway identity/generation checks from
  desired-model matching. A missing/changed model for a successfully Programmed
  HTTPS result returns the existing intent-change sentinel, with a brief comment
  explaining why a silent unmatched result is unsafe.
- Current resolver diagnostics/non-ready status remain intact. The existing
  outside-retry safety handler performs current ownership authorization.
- Seven full-Reconcile cases cover deletion/update, conflict retry, denied status
  persistence, finalizer loss, different generation and denied enforcement.
  Six helper controls preserve HTTP, TLS-disabled, pending/failed provider and
  different UID/generation behavior. Existing post-provider read-failure and HTTP
  stale-evidence regressions pass alongside these (0.525s).
- Focused vet and configured lint passed. Full Gateway race/envtest passed
  (97.630s), as did changed-document Markdown links and whitespace checks.
- Only fake Kubernetes clients/providers and local envtest were used. No live
  Azure E2E, real secret download, Azure resource mutation or pipeline restart ran.
  Suspension is an asynchronous safety attempt, not instantaneous dataplane
  revocation; denied status writes can retain old API readiness.
- Final diff review confirmed that only the approved controller/test changes,
  HTTPS contract, dependency-baseline correction and this breadcrumb changed.
  Implementation publication and remote/PR verification completed.

### Exact checks and results

The following ran through WSL from the repository root:

```sh
# Failed against unchanged production; the fixed cases pass in the suites below.
go test -count=1 ./pkg/controllers/hub/gateway -run "^Test(PostProviderPolicyChangeSuspendsOwnedHTTPS|MissingPostProviderModelPreservesUnrelatedResults)$"

# Passed after the fix, including earlier read-error and HTTP stale-result cases.
go test -count=1 ./pkg/controllers/hub/gateway -run "^Test(PostProviderPolicyChangeSuspendsOwnedHTTPS|MissingPostProviderModelPreservesUnrelatedResults|PostProviderReadFailureSuspendsOnlyOwnedHTTPS|HTTPControllerRejectsStaleReadyEvidence)$"
go vet ./pkg/controllers/hub/gateway
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./pkg/controllers/hub/gateway

# Passed, including standard-CRD envtest.
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway
```

Changed Go files were formatted with the configured
`hack/tools/bin/goimports-latest -w`. Windows checks passed:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-gateway-api.md docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-09-1746-https-post-provider-revocation.md
git diff --check
```

### Changed files

- `pkg/controllers/hub/gateway/http_provisioning.go`: distinguish HTTPS revocation
  from unrelated results and surface the existing intent-change error.
- `pkg/controllers/hub/gateway/origintls_test.go`: policy race and guard controls.
- `docs/design/gep-1748-https-origins-proposal.md`: post-provider revocation rule.
- `docs/design/gep-1748-gateway-api.md`: selected dependency baseline.
- This breadcrumb: requirements, approvals, decisions, checks and publication.

## Publication

Starting head: `931c5485a0683e1438d91ec76d00c1c34a5f4106`.
Refactor parent: `f5808017808f7c7b6797302eb88aae143a10f4f1`.

The tested implementation and dependency-document correction were folded and
published as `f99ffdaf0a6869908d159484c744587da1cb98ec`. Local HEAD, origin, fork
and PR #450 were verified to agree; the branch retains six commits above
origin/main, the refactor parent is unchanged, required trailers remain, and the
worktree was clean.

Pre-fold backup:
`rchinchani/https-origins-before-policy-revocation-20261209-175611`.
This publication closure is a documentation-only amendment; tested Go code is
unchanged. No review threads were resolved.

## References

- [Prior post-provider read-failure fix](2026-12-09-1605-https-post-provider-revalidation.md).
- [HTTPS origins contract](../../../docs/design/gep-1748-https-origins-proposal.md).
- [Dependency baseline](../../../docs/design/gep-1748-gateway-api.md#dependency-baseline).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
