# Scope hub TLS policy status reconciliation

## Requirements and approval

- Review finding: every Gateway reconciliation scans all hub HTTPRoutes and
  repeats uncached policy and ServiceImport reads per rule, causing quadratic API
  work across independently polled Gateways.
- User requested validation before addressing review findings and explicitly
  approved the scoped status refactor on 2026-12-08.
- Preserve operator ownership, shared-policy ancestry, foreign controller status,
  conflict diagnostics, cleanup and current uncached provisioning authorization.
- No live Azure operations, pipeline restart, API or dependency changes.

## Plan and success criteria

1. [x] Add a failing request-count regression with unrelated Gateways and repeated
   references to one backend.
2. [x] Select routes and affected policies through cache indexes; update only the
   current Gateway's ancestor, including stale-entry removal.
3. [x] Reuse policy selection/validation and evaluate each backend condition once
   per pass; preserve uncached authorization at provisioning boundaries.
4. [x] Verify shared/foreign ancestry, target/route/deletion cleanup and conflicts;
   run affected race/envtest, vet, lint and Markdown checks.
5. [ ] Commit, push both remotes and verify PR head and clean worktree.

## Evidence and decisions

- `gateway/controller.go` invokes `reconcileTLSPolicies` on every existing
  Gateway, including deletion, before origin observation/provisioning.
- `gateway/origintls.go` lists every route and policy, traverses every eligible
  route's ancestors and calls `ResolveTLSPolicy` and ServiceImport GET per rule.
- `gatewayresolver/origintls.go` lists policies again inside `ResolveTLSPolicy`.
- Existing HTTPRoute-to-Gateway indexes can narrow status work. Add TLS policy
  target and Fleet-owned ancestor indexes only when TLS is enabled, so HTTP-only
  installations do not acquire a BackendTLSPolicy CRD/cache requirement.
- Cached inventory is appropriate for status, not authorization. Keep the
  uncached resolver's current read behavior and share only pure policy selection.

## Before and after

Before: each polling Gateway recomputes policy status for all Gateways and repeats
reads for identical backend references.

After: each pass handles its own routes, relevant target policies and
previously published ancestors, preserves all unrelated ancestors, and resolves
each backend condition once.

## Implementation and validation

- Added TLS-gated target and Fleet-owned Gateway ancestor indexes, reusing the
  existing HTTPRoute parent index. No cluster-wide policy/route list is needed by
  this status path, including when removing stale entries after retargeting.
- Each Gateway updates only its own ancestor. Preserve other Gateways' and
  controllers' entries, transition times and ordering; unchanged passes do not
  patch status. Retain optimistic locking and the 16-ancestor limit.
- Reuse a pure `SelectTLSPolicy` helper for status and the existing uncached
  resolver. Read each target ServiceImport and route Namespace once per pass.
  Provisioning authorization still obtains a fresh uncached policy inventory.
- A missing-Gateway retry now removes its indexed stale ancestor without invoking
  provisioning. This is necessary because finalization may remove the object
  before a failed policy-status patch can retry; other Gateways no longer perform
  global cleanup on its behalf.
- Updated the shared fake-client fixture to register the actual production TLS
  indexes, rather than duplicating their extraction logic.

Changed files:

- `pkg/controllers/hub/gateway/controller.go`
- `pkg/controllers/hub/gateway/origintls.go`
- `pkg/controllers/hub/gateway/origintls_test.go`
- `pkg/controllers/hub/gateway/dependencies_test.go`
- `pkg/controllers/hub/gatewayresolver/indexes.go`
- `pkg/controllers/hub/gatewayresolver/indexes_test.go`
- `pkg/controllers/hub/gatewayresolver/origintls.go`
- This breadcrumb.

### Red/green evidence

Before the fix, this command failed:

```shell
go test -count=1 ./pkg/controllers/hub/gateway -run "^TestTLSControllerStatusWorkIsScopedToGateway$"
```

With 20 unrelated Gateways and six references to the current backend, the status
pass listed 22 routes, read 26 targets and one Namespace per route, and returned
567 policy objects across 27 policy lists. The passing regression now requires
two relevant routes, one target read, one Namespace read and one policy object
across two indexed cache lists; no unscoped list is permitted.

Additional passing regressions cover shared policy ancestry, foreign controller
preservation, unchanged status/no reordering, route removal and invalidation,
backend changes, policy retargeting, Gateway deletion/disappearance, missing
targets, conflicting policies and unsupported/duplicate index keys.

### Final validation

Executed through WSL using the repository-configured tools:

```shell
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -count=1 -race ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver
go vet ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver
hack/tools/bin/golangci-lint-v1.64.7 run ./pkg/controllers/hub/gateway/... ./pkg/controllers/hub/gatewayresolver/...
```

All passed on the final source. The complete Gateway race suite included real
local envtest CRD admission and dependency watches (105.103s); the resolver race
suite passed (2.478s). Changed Go files were formatted with the configured
`hack/tools/bin/goimports-latest`.

The first full check passed the race suites and vet but failed lint on function
complexity and repeated test strings. Extracted the cohesive single-ancestor
status patch operation and reused test values, then reran all checks above
successfully. No unrelated production changes or lint suppressions were needed.

These checks also passed from PowerShell:

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet .github\.copilot\breadcrumbs\2026-12-08-2017-tls-policy-status-scope.md
git diff --check
```

Publication remains unchecked in this pre-publication snapshot and is recorded in
session task state after remote/PR verification.

## Limitations

This removes quadratic work from policy status reconciliation, not all cached
event fan-out or uncached provisioning inventory. Status is eventually consistent
and never authorizes traffic. Offline/envtest results do not prove live Azure
permissions, provisioning, hostname rotation or end-to-end TLS behavior. No live
Azure operations or pipeline restart were performed.

## References

- PR: <https://github.com/Azure/fleet-networking/pull/450>
- Related lifecycle fix:
  [HTTPS origin replacement](2026-12-08-2000-https-origin-replacement.md).
