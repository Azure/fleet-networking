/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestValidateOriginTLSCRDs(t *testing.T) {
	tests := []struct {
		name      string
		policy    map[string]interface{}
		readError error
		wantError string
	}{
		{name: "only hub policy CRD required", policy: map[string]interface{}{"name": "v1", "served": true}},
		{name: "missing policy CRD", wantError: "backendtlspolicies"},
		{name: "denied CRD read", readError: errors.New("forbidden"), wantError: "forbidden"},
		{name: "old experimental policy version", policy: map[string]interface{}{"name": "v1alpha3", "served": true}, wantError: "serving v1 "},
		{name: "unserved policy version", policy: map[string]interface{}{"name": "v1", "served": false}, wantError: "serving v1 "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &originTLSCRDReader{err: tt.readError, objects: map[string]map[string]interface{}{
				"backendtlspolicies.gateway.networking.k8s.io": tt.policy,
			}}
			err := validateOriginTLSCRDs(context.Background(), reader)
			if tt.wantError == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantError != "" && (err == nil || !strings.Contains(err.Error(), tt.wantError)) {
				t.Fatalf("validation error = %v, want %q", err, tt.wantError)
			}
		})
	}
}

type originTLSCRDReader struct {
	client.Reader
	objects map[string]map[string]interface{}
	err     error
	reads   int
}

func (r *originTLSCRDReader) Get(ctx context.Context, key client.ObjectKey, object client.Object, _ ...client.GetOption) error {
	r.reads++
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("startup CRD read must have a deadline")
	}
	if r.err != nil {
		return r.err
	}
	version := r.objects[key.Name]
	if version == nil {
		return errors.New("CRD not found")
	}
	crd := object.(*unstructured.Unstructured)
	crd.Object["spec"] = map[string]interface{}{"versions": []interface{}{version}}
	return nil
}
