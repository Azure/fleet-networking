# EndpointSliceImport Ownership Troubleshooting Guide

The hub `EndpointSliceExport` controller records which `EndpointSliceExport` each `EndpointSliceImport` was
distributed from, using these annotations on the `EndpointSliceImport`:

| Annotation | Value |
|------------|-------|
| `networking.fleet.azure.com/source-endpointsliceexport-namespace` | Hub namespace of the source `EndpointSliceExport` (the exporting member's reserved namespace) |
| `networking.fleet.azure.com/source-endpointsliceexport-name` | Name of the source `EndpointSliceExport` |
| `networking.fleet.azure.com/source-endpointsliceexport-uid` | UID of the source `EndpointSliceExport` |

The values come from the `EndpointSliceExport` object metadata, never from its (member-controlled) spec.
Once ownership is recorded, the hub controller only updates or withdraws the import when reconciling the recorded
source:

- If an `EndpointSliceImport` records the same namespace and name but a different UID (the export was deleted and
  recreated by the same member cluster), the current export takes it over in place and updates the recorded UID,
  or withdraws it when it is no longer needed.
- If an `EndpointSliceImport` with the same name records a different source, it is left untouched.

These checks govern hub reconciliation only; they do not restrict direct API writes. Member agents can still write
`EndpointSliceImport`s in their own reserved hub namespace, so the source annotations are only as trustworthy as the
set of identities allowed to change them.

## Automatic migration of legacy imports

`EndpointSliceImport`s created by an earlier version of the hub controller have no source annotations. After an
upgrade, the controller can update a legacy import in place if the `ServiceImport` still requests it and
exactly one export on the hub has the same name. The update refreshes the endpoints and records ownership
without deleting and recreating the import.

This is a temporary rollout rule. A unique name does not prove historical ownership: if the sole matching
export is not the original source, the controller can record the wrong owner. Removing the migration rule
later does not undo an adoption. This migration assumes there is no active exploitation and no currently
malicious same-name export. If exploitation is suspected, do not rely on name-only adoption; first investigate
and remove unauthorized exports, then verify or clean up the affected imports.

Imports with partial source annotations, imports without a unique matching export, and legacy imports no
longer requested are not adopted or withdrawn automatically. They retain their last-distributed endpoints.
When a reconciling export encounters an ownership conflict, it logs the conflict and retries every minute.

## Troubleshoot an import that was not adopted

List imports with missing or empty source annotations:

```sh
kubectl get endpointsliceimports -A -o json | jq -r '.items[]
  | select(.metadata.annotations | (
      (.["networking.fleet.azure.com/source-endpointsliceexport-namespace"] // "") == "" or
      (.["networking.fleet.azure.com/source-endpointsliceexport-name"] // "") == "" or
      (.["networking.fleet.azure.com/source-endpointsliceexport-uid"] // "") == ""))
  | "\(.metadata.namespace)/\(.metadata.name)"'
```

Check the same-name exports on the hub with `kubectl get endpointsliceexports -A --field-selector "metadata.name=$name"`.
Resolve any conflicting exports before deleting a blocking import: otherwise the first export reconciled
could create the replacement. If only the intended export remains and the import is still requested,
the controller can recreate it after deletion. This can briefly interrupt traffic.
