# Member TLS Secret E2E fixture

## Requirements and approval

- Replace E2E AKV CSI delivery with member-local Kubernetes TLS Secrets.
- Do not read or modify the pipeline managed identity or its federation.
- Reuse the CI service connection's existing pinned backing-secret read access.
- User approved the delivery plan and requested this as a separate commit.
  Leave the preceding four commits intact.
- Approval covers code and offline checks, not live certificate downloads,
  Azure changes, Kubernetes changes or a new pipeline run.

## Plan and success criteria

1. [x] Add regression coverage for restricted temporary certificate staging,
   download/conversion failures, cleanup and member TLS Secret mounts.
2. [x] Download immediately before HTTPS tests, within the authenticated CI
   task, using a private temporary directory outside checkout/log artifacts.
   Preserve the leaf/intermediate chain and matching private key; never print
   material or pass it through environment variables.
3. [x] Create immutable TLS Secrets only in fresh member namespaces.
   Keep namespace UID-precondition cleanup, application TLS verification,
   metadata-only controllers, isolation and withdrawal behavior.
4. [x] Remove E2E federation lifecycle, serving-identity inputs and unnecessary
   AKS CSI/OIDC/Workload Identity flags. Preserve HTTP defaults and shared-RG
   ownership checks.
5. [x] Update fixture/pipeline documentation, distinguishing customer CSI as
   an independent option, and run targeted tests, vet, lint and E2E compilation.

Delivery is a separate commit with the required trailers, not an amendment or
rewrite of the preceding four commits. Git history records its final identifier.

## Decisions and before/after

Before: CI preflight could read the certificate, but fixture setup additionally
required identity ARM reads and federated-credential writes for member CSI.

After: retain the existing streaming AFD access preflight. HTTPS tests perform
their own exact-version download immediately before use; shell exit/signal
traps remove only their generated files/directory. The Go E2E runner reads
restricted files and creates member application Secrets, never hub keys.
This intentionally puts private keys in member-cluster Kubernetes Secret storage;
existing namespace isolation/RBAC and platform encryption remain important.
Abrupt agent loss cannot execute traps and relies on disposable agent cleanup.

The customer CSI example remains valid and is not changed to require runner
delivery. No Fleet controller receives Secret or Key Vault permissions.

## Implementation and changed files

- `.pipeline/e2e-tests.yaml`: remove federation setup/cleanup and invoke the
  download wrapper only for HTTPS inside the existing authenticated test task.
  Leave the independent streaming AFD preflight and HTTP defaults intact.
- `test/scripts/origin-tls-e2e.sh`: exact-version download, full-chain/key
  conversion, private files, checkout/artifact-path rejection and exit/INT/TERM
  cleanup. Tests mock Azure/make and use disposable local PKCS12 fixtures.
- `test/fixtures/origintls/secret.go` and `secret_test.go`: replace CSI helpers
  with protected-file/key-pair/SAN checks and immutable member TLS Secrets.
  Direct Windows file-permission tests explicitly require Linux/WSL.
- `test/e2e/gateway_private_https_test.go`: retain fresh namespace inventory and
  UID-bound cleanup; create Secrets only through member clients, not the hub.
- `test/e2e/fixtures/https_server.py` and its tests: load `tls.crt`/`tls.key`
  separately; retain verified in-memory handshake, SAN, system trust, server
  usage, seven-day lifetime margin and TLS 1.2 minimum.
- `test/scripts/aks-shared-vnet.sh`, `e2e-config.sh`, `afd_test.go`,
  `afd_certificate_test.go`, `origin_tls_ci_test.go` and
  `origin_tls_secret_test.go`: remove obsolete identity requirements and
  provisioning, test complete-chain preservation and lifecycle failures,
  preserve HTTPS profile ownership/cleanup regressions.
- Delete `test/scripts/origin-tls-federation.sh`; do not attempt to remove
  pre-existing federation from any shared identity.
- Update `test/README.md`, `test/https-origins-certificates.md` and the proposal
  fixture status. Keep the independent customer CSI how-to unchanged.

## Validation and unresolved risks

Passed in Linux/WSL:

```text
go test -count=1 ./test/scripts ./test/fixtures/origintls
go vet ./test/scripts ./test/fixtures/origintls
go test -tags=e2e ./test/e2e -run "^$"
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s test/e2e/fixtures -p "test_*.py" -v
make lint
bash -n test/scripts/origin-tls-e2e.sh test/scripts/aks-shared-vnet.sh test/scripts/e2e-config.sh
```

The nine Python certificate cases passed. New download regressions initially
failed without the wrapper, then passed, including upstream failure despite
valid data, invalid encoding/PFX, missing key, unpinned version, test failure,
TERM cleanup, restrictive modes, complete-chain preservation and rejection of
checkout/log/artifact staging. A test-only error type assertion was changed to
`errors.As` after configured lint rejected it; final lint passed.

Local Markdown validation passed for four changed documents and 30 local
links/anchors, plus balanced fences. PyYAML and Bash validated the pipeline and
nine embedded scripts. The repository's Markdown link checker initially could
not run under WSL Node 18 because of ESM/dependency requirements. It passed under
the available Windows Node 22 runtime using:

```text
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet test\README.md
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet test\https-origins-certificates.md
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet .github\.copilot\breadcrumbs\2026-12-07-1902-origin-tls-secret-fixture.md
```

The first successful checker invocation used `--yes --package markdown-link-check`
to obtain the missing tool; subsequent checks used the installed npm cache.
No repository dependency manifest was changed. Whitespace checks passed.

Offline checks do not prove Azure access, provisioning or AFD traffic. No live
secret download, namespace/Secret creation, identity/RBAC mutation or pipeline
run was performed for this change. Forced agent loss still relies on disposable
agent cleanup; Secrets intentionally place keys in member-cluster storage.

## References

- PR #450.
- [CSI fixture history](2026-11-23-2121-https-akv-csi-fixture.md).
- [Identity-scope history](2026-12-03-0611-origin-identity-scope.md).
- [Fixture runbook](../../../test/https-origins-certificates.md).
- [Key Vault certificate export](https://learn.microsoft.com/azure/key-vault/certificates/how-to-export-certificate).
