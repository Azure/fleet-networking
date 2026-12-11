# Hub-only BackendTLSPolicy first iteration

## Requirements and approval

The reviewer requested that only the hub have BackendTLSPolicy in the first
iteration. The user approved an operator-authored hub policy targeting the
existing ServiceImport, removal of member-policy transport/projection machinery,
and corresponding installation, test and documentation changes.

Members retain their application certificates, HTTPS Service ports and existing
ServiceExport workflow. The hub operator configures shared TLS hostname/System
trust. Member-local policy self-service and policy-based member opt-out are
deferred. No live Azure operations are authorized by this change.

## Plan and success criteria

1. [x] Inspect and document the hub-only contract and affected paths.
2. [x] Resolve a user-managed hub policy without creating, adopting or deleting
   its spec; retain strict HTTPS/private-origin validation and fail-closed
   behavior for missing, invalid or competing policies.
3. [x] Remove member policy watches, flags, RBAC, readiness dependencies,
   exported TLS API metadata, heartbeats and generated hub-policy ownership.
4. [x] Update focused regression/integration/E2E fixtures, chart/install behavior,
   customer how-to and engineering proposal.
5. [x] Run affected offline suites, generation, vet/lint and documentation
   checks; record exact outcomes and unverified live behavior.
6. [ ] Review the final diff, commit and publish the approved PR revision.

## Before and after

Before: member Service-targeted policies are validated/exported with freshness
metadata; the hub reconciles an owned policy and per-member TLS eligibility.

After: one operator-authored same-namespace hub policy targets the logical
ServiceImport. Existing member/private-origin discovery remains authoritative
for origins. The policy supplies shared TLS configuration, not per-member
certificate readiness or a traffic-health guarantee. Serving keys stay local
to member workloads. No HTTP fallback is introduced.

## Decisions

- Preserve default-off hub enablement and the existing Azure SDK boundary.
- Missing/invalid/conflicting hub TLS intent cannot silently become HTTP.
- Preserve ownership checks for provider resources, finalizer cleanup,
  status reporting and baseline MCS behavior.
- Earlier scoped live validation proves the old member-policy implementation,
  not this revised hub-only contract.

## Implementation and validation

### Implemented changes

- `pkg/controllers/hub/gatewayresolver/{backend,route,origintls}.go` resolves
  exactly one current same-namespace ServiceImport-targeted operator policy.
  Complete private-origin inventory/source checks remain. Backend authority is
  bound to target UID and policy UID/generation, not policy status.
- `pkg/controllers/hub/gateway/{controller,origintls}.go` updates only Fleet's
  policy ancestor status with optimistic locking; missing targets and conflicts
  are negative conditions. Operator specs/ownership and foreign-controller
  statuses are preserved. There is no generated-policy lifecycle.
- Removed member `origin_tls.go` startup files and ServiceExport `origintls.go`,
  the internal TLS transport types/deepcopy/schema, freshness helper, member
  watches/flags/RBAC/chart settings, and member-only package-build adjustments.
  `pkg/common/origintls/policy.go` retains strict supported-policy validation.
- Updated the hub startup check and chart RBAC to policy read/watch plus status
  writes and one name-scoped CRD read. Updated `test/scripts/install-afd.sh`,
  command regressions and chart tests: experimental policy CRD on hub only.
- Reworked resolver/controller/envtest tests for operator policies, changes,
  deletion, duplicates, target/read errors and policy/spec preservation.
- Updated `test/e2e/gateway_private_https_test.go`: one hub policy, ordinary
  member exports, verified responses from both members and existing probe
  evidence, followed by UID-guarded policy deletion and sustained negative
  delivery. Status/read failures also reset the withdrawal stability interval.
  The old member-policy opt-out phase is removed.
- Rewrote the HTTPS proposal/how-to around the approved ownership model and
  updated hub/member chart documentation, E2E guide and certificate runbook.
  Historical member-policy live evidence is explicitly not hub-only validation.

### Offline validation

Linux Go/Bash commands ran through WSL with the repository's Go/tool versions.
Envtest used the Makefile-configured setup tool and Kubernetes 1.35.0 assets:
`KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"`.

Passed:

```text
make manifests generate
go test -count=1 ./cmd/hub-gateway-controller-manager ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/gatewaymodel ./pkg/providers/azure/frontdoor ./test/scripts ./test/fixtures/origintls
go test -count=1 -race ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver
go test -count=1 -tags=helm ./test/helm
go test -count=1 -tags=e2e ./test/e2e -run "^TestPrivateHTTP"
go vet ./cmd/hub-gateway-controller-manager ./cmd/member-net-controller-manager ./pkg/common/origintls ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/gatewaymodel ./pkg/controllers/hub/gateway ./pkg/controllers/hub/httproute ./pkg/controllers/member/serviceexport ./test/scripts ./test/fixtures/origintls
go vet ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver
make lint
hack/tools/bin/golangci-lint-v1.64.7 run --build-tags=e2e --new-from-rev=4251178c7d5be0180a29ea8c0a288f39144cb9b5 ./test/e2e/...
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md docs\howtos\gateway-api-afd-configuration.md charts\hub-gateway-controller-manager\README.md charts\member-net-controller-manager\README.md test\README.md test\https-origins-certificates.md .github\.copilot\breadcrumbs\2026-12-08-1740-hub-only-origin-tls.md
git diff --check
```

The initial
`go test -count=1 -race ./cmd/member-net-controller-manager ./pkg/controllers/member/serviceexport ./pkg/controllers/hub/gateway ./pkg/controllers/hub/httproute`
command failed because the new shared-policy fixture
created the same policy inside the member loop; moved creation outside the loop.
Both real gateway envtest specs passed on that attempt, and the complete gateway
package subsequently passed with race detection after the fixture fix and again
after status reconciliation changes. The member manager, ServiceExport and
HTTPRoute packages passed their original run; the combined command's first
overall result was failure solely from that fixed gateway fixture.

Initial lint findings (complexity/repeated strings) were corrected and lint
rerun successfully. Two current Gateway API website paths returned 404 during
link checks; replaced the reference with the pinned upstream policy type source.
All seven changed Markdown documents then passed link checks.

Generation removed the TLS API fields and refreshed RBAC to current markers.
Unrelated dependency-only CRD description changes were excluded; generated Go
files were formatted with the configured goimports. No dependencies changed.
The tagged lint check is changed-line scoped because the pre-existing broader
E2E-tagged goconst issue is outside this revision.

### Remaining limits and publication

No Azure provisioning, test, certificate download or cleanup was performed.
Hub-only installed-controller live behavior and the full negative/rotation
matrix remain unverified. Full `make test` / `make reviewable` were not run;
the affected suites and checks above were selected instead.

The pre-change published PR is preserved as
`rchinchani/https-origins-before-hub-only-20261208` at `4251178`.
This record precedes the revision commit/push; publication and remote-head
verification are the final step and are recorded in the PR/git history.

## References

- [HTTPS proposal](../../../docs/design/gep-1748-https-origins-proposal.md)
- [Customer how-to](../../../docs/howtos/gateway-api-afd-configuration.md)
- [Prior implementation](2026-11-23-1917-https-origins-implementation.md)
- [TLS Secret fixture](2026-12-07-1902-origin-tls-secret-fixture.md)
