# Enable TLS and its AFD proof by default

## Requirements and approval

- User: "TLS should be enabled by default."
- Approved interpretation: TLS capability defaults on when AFD is enabled; AFD
  itself remains opt-in, HTTP listeners are not converted, and explicit TLS
  opt-out remains supported.
- User additionally requested TLS tests enabled by default and reiterated that
  TLS can be turned off.
- No live Azure operations or pipeline restart are authorized by this change.
- Follow-up review requests: require HTTPS coverage in AFD CI, select the latest
  certificate after rotation, and upgrade Gateway API to 1.4.0 with stable
  `BackendTLSPolicy` v1.
- User approved the expanded plan and explicitly retained the local
  controller/chart TLS opt-out. CI will not expose that opt-out.
- User requested brief clarifying comments and folding these changes into the
  existing hub-only refactor commit.

## Plan and success criteria

1. [x] Update startup, Helm and shell/CI regressions first; reproduce failures.
2. [x] Default TLS capability and AFD HTTPS proof on, retaining explicit opt-outs,
   AFD-off isolation and fail-closed prerequisite validation.
3. [x] Update installation, upgrade, customer and test guidance, including the
   newly required hub policy CRD and certificate inputs for default AFD runs.
4. [x] Run affected offline tests, Helm rendering/lint, vet/lint, shell syntax and
   Markdown checks; document exact results and limitations.
5. [x] Upgrade Gateway API, types, served-version checks, installation and
   examples to 1.4.0 / BackendTLSPolicy v1; test actual stable CRDs.
6. [x] Resolve the latest backing-secret version once per CI job, validate it
   before setup, and reuse that exact version for download. Test failures and
   explicit version overrides without reading live secrets.
7. [x] Make HTTPS mandatory in AFD CI, keeping local HTTP-only testing controls
   and non-AFD isolation; synchronize customer and operator guidance.
8. [x] Back up published history, fold into the refactor commit, publish with
   exact-head leases, and verify the PR head and clean worktree.

## Decisions

- Binary/chart: TLS defaults true but has no effect while AFD is disabled.
- `--enable-origin-tls=false` / `enableOriginTLS=false` preserves an HTTP-only
  installation without the policy CRD, watch or policy RBAC.
- E2E configuration: capability defaults to AFD selection; HTTPS proof defaults
  to capability selection. Either can be explicitly disabled; requesting HTTPS
  proof with disabled capability remains an error.
- Pipeline: remove `enableOriginTLS`; every AFD job selects HTTPS. `afdOnly`
  remains false. Local shell/chart/binary opt-outs remain supported.
- Pipeline certificate input defaults to `latest`. Preflight resolves and pins
  its immutable version once, before setup; later reads never follow a rotating
  unversioned reference. Explicit exact-version overrides remain supported.
- Stable policy API: Gateway API 1.4.0 standard channel, v1 only at controller
  startup. Older installations must update the hub CRDs before upgrading.
- Certificate custody, approved environment requirements, retained-fixture
  restrictions and all TLS validation/authorization remain unchanged.

## Before and after

Before: AFD requires separate TLS capability and HTTPS proof opt-ins.

After: an AFD-enabled hub supports HTTPS by default; local AFD E2E selects the
HTTPS proof by default, while AFD CI requires it. Missing stable policy CRDs or
fixture inputs fail explicitly. Local TLS/HTTP-proof opt-outs remain supported.
CI selects the latest certificate once and pins its version for the job.

## Implementation and validation

- Initial default regressions reproduced failures before implementation.
- Default manager/script suites pass after correcting three legacy HTTP fixture
  assumptions. Real Helm tests exposed an overly broad assertion rejecting the
  existing name-scoped CRD read; adjust that assertion without widening RBAC.
- Expanded regressions reproduced rejection of stable v1, acceptance of the old
  experimental version, lack of latest-version resolution/publication, and the
  unwanted CI coverage opt-out.
- Upgraded only the Gateway API module and its two checksums; `go mod tidy`
  changed no other dependencies. Migrated all policy, target-reference and
  ancestor-status types to v1, including watches, indexes, readiness and fixtures.
- API 1.4 renames listener TLS to `ListenerTLSConfig`, moves client validation
  and backend client certificates under Gateway `spec.tls`, and renames the
  requested-address type. Updated call sites and preserved fail-closed rejection
  in listener validation, route attachment, Gateway acceptance and policy status.
  Regression tests cover empty/frontend/backend TLS settings and withdrawal.
- The Gateway envtest suite now installs the dependency's actual **standard**
  CRDs. Its race/envtest run passed, as did the real Helm render/strict-lint
  suite and offline E2E compilation. Manager/scripts/resolver/route/class race
  suites passed separately during the migration.
- Preflight tests cover latest resolution once, pinned overrides, denied lookup
  or value reads, malformed/missing IDs, invalid encoding/PFX and missing keys.
  Only successful validation publishes the resolved version for later steps.
- Gateway API 1.4 makes `PortNumber` an alias; removed four now-unnecessary
  conversions reported by the configured linter, without changing port checks.
- Added brief comments at default derivation, mandatory CI selection,
  certificate-version resolution and the moved client-validation guard.
- No live Azure run, certificate read, CRD upgrade, provisioning or pipeline
  restart has been performed.

## Final validation

All commands below passed under the repository-selected Go version. Linux Go,
Helm and shell commands ran through WSL; link checks used Windows Node.

```bash
go mod tidy
export KUBEBUILDER_ASSETS="$(hack/tools/bin/setup-envtest-release-0.22 use 1.35.0 -p path)"
go test -race -count=1 ./pkg/controllers/hub/gateway
go test -race -count=1 -skip "^TestAPIs$" ./cmd/hub-gateway-controller-manager ./test/scripts ./pkg/common/origintls ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute ./pkg/controllers/hub/gatewayclass
go test -count=1 -tags=helm ./test/helm
go test -run "^$" ./test/e2e
go vet -tags=helm ./cmd/hub-gateway-controller-manager ./test/scripts ./test/helm ./test/e2e ./pkg/common/origintls ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute ./pkg/controllers/hub/gatewayclass
hack/tools/bin/golangci-lint-v1.64.7 run --max-same-issues=0 --build-tags=helm ./cmd/hub-gateway-controller-manager ./test/scripts ./test/helm ./test/e2e ./pkg/common/origintls ./pkg/controllers/hub/gateway ./pkg/controllers/hub/gatewayresolver ./pkg/controllers/hub/httproute ./pkg/controllers/hub/gatewayclass
bash -n test/scripts/e2e-config.sh test/scripts/install-afd.sh test/scripts/origin-tls-e2e.sh
git diff --check
```

The full Gateway race/envtest command ran the actual 1.4 standard schemas and
passed in approximately 99 seconds. The later unit run skips only the already
completed `TestAPIs` suite after alias-only cleanup. The E2E command compiles
the suite without running its live setup or tests.

```powershell
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet charts\hub-gateway-controller-manager\README.md docs\howtos\gateway-api-afd-configuration.md docs\design\gep-1748-https-origins-proposal.md docs\design\gep-1748-gateway-api.md test\README.md test\https-origins-certificates.md .github\.copilot\breadcrumbs\2026-12-09-0437-default-afd-tls.md
```

## Changed files

- Dependency: `go.mod`, `go.sum`.
- Manager: `cmd/hub-gateway-controller-manager/main*.go`, `origin_tls*.go`,
  `readiness*.go`.
- Policy contract: `pkg/common/origintls/policy.go`.
- Hub Gateway: `controller*.go`, `dependencies_test.go`, `listeners.go`,
  `origintls*.go`, `suite_test.go`; resolver: `backend.go`, `indexes*.go`,
  `origintls*.go`, `route.go`; HTTPRoute: `controller.go`.
- Chart: hub values, deployment, validation helpers and README; chart regressions:
  `test/helm/gateway_chart_test.go`, `origin_tls_chart_test.go`.
- CI/fixtures: `.pipeline/e2e-tests.yaml`; `test/scripts/e2e-config.sh`,
  `install-afd.sh`, `origin-tls-e2e.sh`, `afd_certificate_test.go`,
  `afd_commands_test.go`, `afd_test.go`, `origin_tls_ci_test.go`;
  `test/e2e/e2e_test.go`, `gateway_private_https_test.go`.
- Guides: `docs/design/gep-1748-gateway-api.md`,
  `docs/design/gep-1748-https-origins-proposal.md`,
  `docs/howtos/gateway-api-afd-configuration.md`, `test/README.md`,
  `test/https-origins-certificates.md`, and this breadcrumb.

## Publication and remaining risks

- Backup: `rchinchani/https-origins-before-tls-v1-fold-20261209-050611`,
  preserving published refactor `442f397`.
- Folded into the existing refactor with its earlier parent unchanged. Published
  to origin and fork using exact-old-head leases; verified the matching PR #450
  head, six-commit branch history and clean worktree. This closure changes only
  the breadcrumb; final publication is verified again after its amendment.
- Existing experimental policy storage requires coordinated CRD migration or an
  approved disposable-hub rebuild. Fresh-schema envtest does not prove a live
  in-place storage upgrade.
- Default AFD startup now requires the stable policy CRD, even for existing HTTP
  listeners, unless locally opted out. CI now always needs approved HTTPS inputs.
- Latest-version discovery and reuse are tested with mocked Azure CLI commands;
  live permissions, rotation, provisioning and traffic still require an
  independently approved pipeline run.

## References

- PR: <https://github.com/Azure/fleet-networking/pull/450>
- [Hub-only refactor](2026-12-08-1740-hub-only-origin-tls.md).
