/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package main

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Readers must bypass the managers' caches: these checks run before cache startup.
func validateOriginTLSCRDs(ctx context.Context, policyReader client.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	checks := []struct {
		reader  client.Reader
		name    string
		version string
	}{
		{policyReader, "backendtlspolicies.gateway.networking.k8s.io", "v1"},
	}
	for _, check := range checks {
		crd := &unstructured.Unstructured{}
		crd.SetGroupVersionKind(schema.GroupVersionKind{
			Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition",
		})
		if err := check.reader.Get(ctx, client.ObjectKey{Name: check.name}, crd); err != nil {
			return fmt.Errorf("read required origin TLS CRD %s: %w", check.name, err)
		}
		versions, _, err := unstructured.NestedSlice(crd.Object, "spec", "versions")
		if err != nil {
			return fmt.Errorf("read versions of origin TLS CRD %s: %w", check.name, err)
		}
		ready := false
		for _, raw := range versions {
			version, ok := raw.(map[string]interface{})
			if !ok || version["name"] != check.version || version["served"] != true {
				continue
			}
			ready = true
			break
		}
		if !ready {
			return fmt.Errorf("origin TLS requires %s serving %s with the required schema; install upgraded CRDs before enabling", check.name, check.version)
		}
	}
	return nil
}
