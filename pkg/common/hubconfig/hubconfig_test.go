/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package hubconfig

import (
	"encoding/base64"
	"fmt"
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/client-go/rest"
)

func TestPrepareHubConfig(t *testing.T) {
	var (
		fakeHubhubServerURLEnvVal       = "fake-hub-server-url"
		fakeConfigtokenConfigPathEnvVal = "testdata/fake-config-path" //nolint:gosec
		fakeCerhubCA                    = []byte("fake-certificate-authority")
		fakeCerhubCAEnvVal              = base64.StdEncoding.EncodeToString(fakeCerhubCA)
	)

	testCases := []struct {
		name                 string
		environmentVariables map[string]string
		tlsClientInsecure    bool
		validate             func(t *testing.T, config *rest.Config, err error)
	}{
		{
			name:                 "environment variable `HUB_SERVER_URL` is not present - error",
			environmentVariables: map[string]string{tokenConfigPathEnvKey: fakeConfigtokenConfigPathEnvVal, hubCAEnvKey: fakeCerhubCAEnvVal},
			tlsClientInsecure:    false,
			validate: func(t *testing.T, _ *rest.Config, err error) {
				if err == nil {
					t.Errorf("expect return error if HUB_SERVER_URL not present")
				}
			},
		},
		{
			name:                 "environment variable `CONFIG_PATH` is not present - error",
			environmentVariables: map[string]string{hubServerURLEnvKey: fakeHubhubServerURLEnvVal, hubCAEnvKey: fakeCerhubCAEnvVal},
			tlsClientInsecure:    false,
			validate: func(t *testing.T, _ *rest.Config, err error) {
				if err == nil {
					t.Errorf("expect return error if CONFIG_PATH not present")
				}
			},
		},
		{
			name:                 "environment variable `HUB_CERTIFICATE_AUTHORITY` is not present when tlsClientInsecure is false - use OS's CA bundle",
			environmentVariables: map[string]string{hubServerURLEnvKey: fakeHubhubServerURLEnvVal, tokenConfigPathEnvKey: fakeConfigtokenConfigPathEnvVal},
			tlsClientInsecure:    false,
			validate: func(t *testing.T, config *rest.Config, err error) {
				if err != nil {
					t.Errorf("not expect error but actually get error %s", err)
				}
				wantConfig := &rest.Config{
					BearerTokenFile: fakeConfigtokenConfigPathEnvVal,
					Host:            fakeHubhubServerURLEnvVal,
					TLSClientConfig: rest.TLSClientConfig{
						Insecure: false,
					},
				}
				if !cmp.Equal(config, wantConfig) {
					t.Errorf("got hub config %+v, want %+v", config, wantConfig)
				}
			},
		},
		{
			name:                 "environment variable `HUB_CERTIFICATE_AUTHORITY` is not present when tlsClientInsecure is true - use insecure TLS",
			environmentVariables: map[string]string{hubServerURLEnvKey: fakeHubhubServerURLEnvVal, tokenConfigPathEnvKey: fakeConfigtokenConfigPathEnvVal},
			tlsClientInsecure:    true,
			validate: func(t *testing.T, config *rest.Config, err error) {
				if err != nil {
					t.Errorf("not expect error but actually get error %s", err)
				}
				wantConfig := &rest.Config{
					BearerTokenFile: fakeConfigtokenConfigPathEnvVal,
					Host:            fakeHubhubServerURLEnvVal,
					TLSClientConfig: rest.TLSClientConfig{
						Insecure: true,
					},
				}
				if !cmp.Equal(config, wantConfig) {
					t.Errorf("got hub config %+v, want %+v", config, wantConfig)
				}
			},
		},
		{
			name:                 "hub configuration preparation is done when all requirements meet - use CAData",
			environmentVariables: map[string]string{hubServerURLEnvKey: fakeHubhubServerURLEnvVal, tokenConfigPathEnvKey: fakeConfigtokenConfigPathEnvVal, hubCAEnvKey: fakeCerhubCAEnvVal},
			tlsClientInsecure:    false,
			validate: func(t *testing.T, config *rest.Config, err error) {
				if err != nil {
					t.Errorf("not expect error but actually get error %s", err)
				}
				wantConfig := &rest.Config{
					BearerTokenFile: fakeConfigtokenConfigPathEnvVal,
					Host:            fakeHubhubServerURLEnvVal,
					TLSClientConfig: rest.TLSClientConfig{
						Insecure: false,
						CAData:   fakeCerhubCA,
					},
				}
				if !cmp.Equal(config, wantConfig) {
					t.Errorf("got hub config %+v, want %+v", config, wantConfig)
				}
			},
		},
		{
			name:                 "environment variable `HUB_KUBE_HEADER` exists - config have WrapTransport",
			environmentVariables: map[string]string{hubServerURLEnvKey: fakeHubhubServerURLEnvVal, hubKubeHeaderEnvKey: "custom-header: value", tokenConfigPathEnvKey: fakeConfigtokenConfigPathEnvVal},
			tlsClientInsecure:    true,
			validate: func(t *testing.T, config *rest.Config, err error) {
				if err != nil {
					t.Errorf("not expect error but actually get error %s", err)
				}

				if config.WrapTransport == nil {
					t.Error("config.WrapTransport should not be nil if having HUB_KUBE_HEADER system variable")
				}
			},
		},
		{
			name:                 "environment variable `HUB_KUBE_HEADER` has wrong format - error",
			environmentVariables: map[string]string{hubServerURLEnvKey: fakeHubhubServerURLEnvVal, hubKubeHeaderEnvKey: "wrong header format", tokenConfigPathEnvKey: fakeConfigtokenConfigPathEnvVal},
			tlsClientInsecure:    true,
			validate: func(t *testing.T, _ *rest.Config, err error) {
				if err == nil {
					t.Errorf("expect error about wrong header format but not")
				}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for envKey, envVal := range tc.environmentVariables {
				t.Setenv(envKey, envVal)
			}

			hubConfig, err := PrepareHubConfig(tc.tlsClientInsecure)
			tc.validate(t, hubConfig, err)
		})
	}
}

func TestFetchMemberClusterNamespace(t *testing.T) {
	memberCluster := "cluster-a"
	testCases := []struct {
		name     string
		envKey   string
		envValue string
		want     string
		wantErr  bool
	}{
		{
			name:     "environment variable is present",
			envKey:   "MEMBER_CLUSTER_NAME",
			envValue: memberCluster,
			want:     fmt.Sprintf(HubNamespaceNameFormat, memberCluster),
			wantErr:  false,
		},
		{
			name:    "environment variable is not present",
			envKey:  "MEMBER_CLUSTER_NAME",
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.envValue) == 0 {
				os.Unsetenv(tc.envKey)
			} else {
				os.Setenv(tc.envKey, tc.envValue)
			}
			got, err := FetchMemberClusterNamespace()
			if (err != nil) != tc.wantErr {
				t.Fatalf("FetchMemberClusterNamespace() got err %v, want err %v", err, tc.wantErr)
			}

			if tc.wantErr {
				return
			}

			if got != tc.want {
				t.Errorf("FetchMemberClusterNamespace() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMemberClusterIDFromNamespace(t *testing.T) {
	tests := []struct {
		namespace string
		want      string
		wantErr   bool
	}{
		{namespace: "fleet-member-member-a", want: "member-a"},
		{namespace: "fleet-member-", wantErr: true},
		{namespace: "member-a", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.namespace, func(t *testing.T) {
			got, err := MemberClusterIDFromNamespace(tt.namespace)
			if (err != nil) != tt.wantErr {
				t.Fatalf("MemberClusterIDFromNamespace() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("MemberClusterIDFromNamespace() = %q, want %q", got, tt.want)
			}
		})
	}
}
