# HTTPS origin E2E test secret

## Requirements and decision

User approved branching from `rchinchani/https-origins-proposal` and replacing
the E2E origin CSI/workload identity fixture with a temporary agent download and
per-member Kubernetes TLS secrets. No live Azure E2E without separate approval.

## Plan

1. [x] Trace certificate, workload creation and cleanup; retain the HTTPS proof.
2. [x] Implement protected temporary PFX download, TLS secret fixture and cleanup.
3. [x] Update affected tests and documentation; verify offline.
4. [x] Report branch and unverified live behavior.

## Implementation and validation

- The test step fetches the pinned PFX using the pipeline identity, extracts
  PEM files into an owner-only temporary directory and removes them on exit.
- The test validates the key pair and hostname, creates a TLS secret in each
  fresh member namespace, mounts it read-only and deletes the namespaces.
  The HTTPS traffic, SNI and trust assertions remain unchanged.
- Removed the test-only CSI/federation setup and its obsolete tests.
- `go test -count=1 ./test/fixtures/origintls ./test/scripts`, `go vet` on
  those packages, E2E compilation, Python fixture tests and `git diff --check`
  passed. Mocked pipeline tests cover success, denied/invalid reads, test
  failure, private file permissions and cleanup.
- No live Azure operations were run. The private key now exists temporarily on
  the agent and in member Kubernetes secrets; abrupt termination or failed
  namespace cleanup may leave copies requiring investigation.
