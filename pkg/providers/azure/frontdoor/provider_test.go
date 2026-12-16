/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

func TestGatewayProviderScopesEveryOperation(t *testing.T) {
	scope, first := ownershipFixture()
	first.ResourceGroup = scope.ResourceGroup
	second := first
	second.ResourceGroup, second.UID = "other-rg", "other-uid"
	owners := []GatewayOwner{first, second}

	ids := make(map[GatewayOwner]string)
	profiles := make(map[string][]byte)
	for _, owner := range owners {
		scope.ResourceGroup = owner.ResourceGroup
		root, err := BuildRootRequests(scope, owner)
		if err != nil {
			t.Fatal(err)
		}
		ids[owner] = root.ProfileID
		// The profile exists at the expected ARM ID, but belongs to another hub.
		foreign := owner
		foreign.HubUID = "other-hub"
		profile := root.Profile
		profile.ID, profile.Tags = &root.ProfileID, ownerTags(foreign)
		profiles[root.ProfileID], err = json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
	}
	transport := cleanupTransport(func(r *http.Request) (*http.Response, error) {
		body, ok := profiles[r.URL.Path]
		if !ok || r.Method != http.MethodGet {
			return nil, fmt.Errorf("unexpected ARM operation: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
	})
	p, err := NewGatewayProvider(scope.SubscriptionID, cleanupCredential{}, &arm.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: transport, Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range owners {
		t.Run(owner.ResourceGroup, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			model := backendModel()
			model.UID = owner.UID
			for _, op := range []struct {
				name string
				run  func() error
			}{
				{"provision", func() error { _, err := p.ReconcileHTTPPreview(ctx, owner, model); return err }},
				{"observe", func() error { _, err := p.Observe(ctx, owner, model); return err }},
				{"suspend", func() error { _, err := p.SuspendEndpoint(ctx, owner); return err }},
				{"withdraw", func() error { _, err := p.WithdrawHTTPPreview(ctx, owner); return err }},
				{"delete", func() error { _, err := p.DeleteProfile(ctx, owner); return err }},
			} {
				var conflict *OwnershipConflictError
				if err := op.run(); !errors.As(err, &conflict) || conflict.ProfileID != ids[owner] {
					t.Errorf("%s: got %v, want ownership refusal for %s", op.name, err, ids[owner])
				}
			}
		})
	}
}
