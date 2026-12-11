/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gatewayresolver

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/origintls"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
)

// TargetsTLSBackend identifies a local Fleet ServiceImport policy target.
func TargetsTLSBackend(policy *gatewayv1.BackendTLSPolicy, namespace, name string) bool {
	if policy.Namespace != namespace {
		return false
	}
	for _, target := range policy.Spec.TargetRefs {
		if string(target.Group) == fleetnetv1alpha1.GroupVersion.Group && target.Kind == serviceImportKind && string(target.Name) == name {
			return true
		}
	}
	return false
}

// ResolveTLSPolicy reads operator-owned hub intent; status is not authorization.
func ResolveTLSPolicy(ctx context.Context, reader client.Reader, namespace, name string) (*gatewayv1.BackendTLSPolicy, error) {
	var policies gatewayv1.BackendTLSPolicyList
	if err := reader.List(ctx, &policies, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("read hub BackendTLSPolicies: %w", err)
	}
	return SelectTLSPolicy(policies.Items, namespace, name)
}

// SelectTLSPolicy validates one inventory snapshot without reading policy status.
// Authorization callers must obtain that inventory through an uncached reader.
func SelectTLSPolicy(policies []gatewayv1.BackendTLSPolicy, namespace, name string) (*gatewayv1.BackendTLSPolicy, error) {
	var selected *gatewayv1.BackendTLSPolicy
	// Invalid duplicates still conflict; never select a winner by filtering them out.
	for i := range policies {
		policy := &policies[i]
		if !TargetsTLSBackend(policy, namespace, name) {
			continue
		}
		if selected != nil {
			return nil, newResolutionError("ConflictingTLSPolicies", true, "multiple hub BackendTLSPolicies target ServiceImport %s/%s", namespace, name)
		}
		selected = policy
	}
	if selected == nil {
		return nil, newResolutionError("TLSPolicyNotFound", true, "HTTPS requires a hub BackendTLSPolicy targeting ServiceImport %s/%s", namespace, name)
	}
	if err := origintls.Validate(selected); err != nil {
		return nil, newResolutionError("InvalidTLSPolicy", true, "hub BackendTLSPolicy %s/%s: %v", selected.Namespace, selected.Name, err)
	}
	if selected.UID == "" || selected.Generation < 1 {
		return nil, newResolutionError("InvalidTLSPolicy", true, "hub BackendTLSPolicy requires an observed UID and generation")
	}
	return selected, nil
}

func resolveBackendTLS(ctx context.Context, reader client.Reader, backend *gatewaymodel.Backend) error {
	policy, err := ResolveTLSPolicy(ctx, reader, backend.Namespace, backend.Name)
	if err != nil {
		return err
	}
	backend.TLSHostname = string(policy.Spec.Validation.Hostname)
	// Status-only changes must not invalidate an unchanged authorization snapshot.
	backend.TLSProvenance = fmt.Sprintf("%s:%d", policy.UID, policy.Generation)
	return nil
}
