# Use standard Gateway API startup checks for origin TLS

## Requirements and approval

- User approved removing the bespoke BackendTLSPolicy CRD-definition preflight,
  retaining typed `v1` informer/index setup and required cache readiness.
- Remove only its CRD-definition RBAC; preserve policy resource/status permissions,
  TLS opt-out and no silent fallback to experimental API versions.
- Update focused tests and documentation, with brief clarifying comments where
  non-obvious behavior needs explanation.
- User requested all fixes in this review round in a separate commit. Do not
  amend the existing HTTPS refactor commit.

## Plan and success criteria

1. [x] Add regressions proving TLS startup needs no CRD-definition reads, missing
   or unserved `v1` fails normal setup, and required cache readiness remains.
2. [x] Remove the validator/call/tests and CRD-read RBAC marker/chart rule;
   regenerate manifests and update startup/opt-out documentation.
3. [x] Run manager/Helm suites and affected package analysis; regenerate
   manifests, check changed docs and review the final diff.
4. [x] Prepare the verified review-only diff for a new commit with required
   trailers and unchanged refactor parent; record delivery verification in Git
   and the session rather than amend the existing refactor.

## Decisions and behavior

- No new generalized CRD preflight is introduced. BackendTLSPolicy follows the
  same registration/cache-readiness mechanism as Gateway and HTTPRoute.
- This intentionally removes the special 15-second CRD GET check. Missing or
  unserved `v1` is handled through normal API mapping/informer initialization;
  policy list/watch authorization failures can leave the cache unsynchronized
  and the manager unready rather than force immediate process exit.
- Only initial cache synchronization is promised, not continuous API freshness.
  Keep policy read/watch/status permissions and disabled-mode isolation.
- Historical breadcrumbs are records of earlier behavior, not current guidance;
  update current chart/design documentation instead of rewriting history.
- No live Azure operations or pipeline restart are approved.

## Implementation and validation

- New startup expectations reproduce the unnecessary CRD GET dependency; the
  rendered-chart regression reproduces its unnecessary permission grant.
- Native controller-runtime setup tests (static REST mapper, no network) already
  confirm both missing policy APIs and experimental-only `v1alpha3` mappings
  reject required `v1` registration. TLS-enabled registration succeeds when `v1`
  is mapped, without contacting Kubernetes or Azure. The HTTP-only control
  succeeds without any policy API mapping.
- Existing readiness regressions now also cover policy-informer initialization
  failure and stopped-policy readiness, preserving optional TLS registration.
- Test managers use the repository's existing `SkipNameValidation` test pattern:
  independent, unstarted managers intentionally reuse controller names.
- Removed the dedicated validator/call/tests, chart grant and generation marker.
  Added a brief readiness comment and updated the chart/design startup contract.
- `make manifests` regenerated the expected removal in `config/rbac/role.yaml`.
  It also refreshed unrelated Kubernetes field descriptions in three existing
  CRD manifests. Those generator-only description changes were restored to the
  clean starting tree; no API/schema changes belong in this review fix.
- Focused startup/readiness tests passed (0.123s); final complete manager race
  tests passed (3.205s). The complete Helm suite, including native chart lint, passed
  (33.186s); Helm-tagged vet/lint and manager/controller vet/lint passed.
- The first parallel non-Helm lint attempt hit golangci-lint's shared runner
  lock while the Helm lint was running; rerunning serially passed. No code/lint
  suppressions were introduced.
- Changed-document links and whitespace checks passed. Final scope is 13 tracked
  paths plus this breadcrumb; no unrelated CRD manifest drift remains.
- Exact validation commands (Go/Make/tool commands run in WSL):
  - `make manifests` - passed; retained only the relevant RBAC output.
  - `go test -count=1 ./cmd/hub-gateway-controller-manager -run "^Test(Run_ManagesStartupLifecycle|SetupControllers.*|GatewayCacheReadiness.*)$"` - passed.
  - `go test -race -count=1 ./cmd/hub-gateway-controller-manager` - passed.
  - `go vet ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gateway` - passed.
  - `go test -tags=helm -count=1 ./test/helm` - passed.
  - `go vet -tags=helm ./test/helm` - passed.
  - `hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gateway` - passed.
  - `hack/tools/bin/golangci-lint-v1.64.7 run --build-tags=helm --max-same-issues=0 ./test/helm` - passed.
  - `npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet charts\hub-gateway-controller-manager\README.md docs\design\gep-1748-https-origins-proposal.md .github\.copilot\breadcrumbs\2026-12-11-0014-remove-origin-tls-crd-preflight.md` - passed.
  - `git diff --check` - passed.
- No live Azure/E2E validation was performed. No runtime Gateway controller
  behavior changed; its only source change removes the obsolete RBAC marker.
  Native startup tests use static REST mapping/fake cache state, not envtest or
  a live Kubernetes API. Initial readiness does not prove ongoing API freshness.

## Commit

Starting refactor head: `8b7e8c854716964e6a1059a08fc51d339817a7b3`.
The new review-fix commit must have this exact parent. The commit containing
this breadcrumb identifies the review fixes; final delivery checks verify its
parent, tested tree, required trailers and clean worktree. No push is included
in this review round.

## References

- [HTTPS origins proposal](../../../docs/design/gep-1748-https-origins-proposal.md).
- [Gateway chart](../../../charts/hub-gateway-controller-manager/README.md).
- [Prior TLS baseline work](2026-12-09-0437-default-afd-tls.md).
- PR: <https://github.com/Azure/fleet-networking/pull/450>.
