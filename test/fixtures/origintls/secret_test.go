/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package origintls

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

func fixtureEnvironment(t *testing.T) map[string]string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("owner-only fixture files require POSIX permissions; run under Linux/WSL")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"origin.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(14 * 24 * time.Hour)}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, block := range map[string]*pem.Block{
		"tls.crt": {Type: "CERTIFICATE", Bytes: certificate},
		"tls.key": {Type: "PRIVATE KEY", Bytes: privateKey},
	} {
		if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return map[string]string{
		"ORIGIN_TLS_NAMESPACE": "https-proof-secret", "ORIGIN_TLS_HOSTNAME": "origin.example.com",
		"ORIGIN_CERT_CHAIN_FILE": filepath.Join(dir, "tls.crt"), "ORIGIN_KEY_FILE": filepath.Join(dir, "tls.key"),
	}
}

func TestSecretEnvironmentRejectsMissingAndUnsafeInputs(t *testing.T) {
	env := fixtureEnvironment(t)
	for name := range env {
		t.Run("missing "+name, func(t *testing.T) {
			if _, err := FromEnv(func(key string) string {
				if key == name {
					return ""
				}
				return env[key]
			}); err == nil {
				t.Fatal("missing input accepted")
			}
		})
	}
	for _, tt := range []struct{ name, value string }{
		{"ORIGIN_TLS_NAMESPACE", "kube-system"}, {"ORIGIN_TLS_NAMESPACE", "https-proof-"},
		{"ORIGIN_TLS_HOSTNAME", "*.example.com"}, {"ORIGIN_CERT_CHAIN_FILE", "relative.crt"},
		{"ORIGIN_KEY_FILE", "inline-private-key"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := FromEnv(func(key string) string {
				if key == tt.name {
					return tt.value
				}
				return env[key]
			}); err == nil {
				t.Fatal("unsafe input accepted")
			}
		})
	}
}

func TestMemberTLSSecretAndMount(t *testing.T) {
	env := fixtureEnvironment(t)
	config, err := FromEnv(func(key string) string { return env[key] })
	if err != nil {
		t.Fatal(err)
	}
	secret, err := config.Secret()
	if err != nil {
		t.Fatal(err)
	}
	if secret.Namespace != config.Namespace || secret.Type != corev1.SecretTypeTLS || !ptr.Deref(secret.Immutable, false) {
		t.Fatal("fixture must create an immutable TLS Secret in its own namespace")
	}
	for key, path := range map[string]string{corev1.TLSCertKey: config.CertificateFile, corev1.TLSPrivateKeyKey: config.KeyFile} {
		expected, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(secret.Data[key], expected) {
			t.Fatalf("Secret did not preserve the complete %s file", key)
		}
	}
	deployment := &appsv1.Deployment{}
	deployment.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app"}}
	if err := config.Configure(deployment); err != nil {
		t.Fatal(err)
	}
	pod := deployment.Spec.Template.Spec
	mount, volume := pod.Containers[0].VolumeMounts[0], pod.Volumes[0]
	if deployment.Namespace != config.Namespace || pod.ServiceAccountName != "" || ptr.Deref(pod.AutomountServiceAccountToken, true) ||
		mount.Name != volume.Name || !mount.ReadOnly || mount.MountPath != "/tls" || mount.SubPath != "" || volume.CSI != nil ||
		volume.Secret == nil || volume.Secret.SecretName != secret.Name || ptr.Deref(volume.Secret.DefaultMode, 0) != 0o400 {
		t.Fatal("application must mount only its read-only TLS Secret without API tokens or CSI")
	}
}

func TestSecretPreservesTLSParserErrorWithoutKeyContents(t *testing.T) {
	for _, fault := range []string{"invalid certificate", "invalid key", "mismatched key"} {
		t.Run(fault, func(t *testing.T) {
			env := fixtureEnvironment(t)
			config, err := FromEnv(func(key string) string { return env[key] })
			if err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "invalid certificate":
				err = os.WriteFile(config.CertificateFile, []byte("invalid-certificate-fixture"), 0o600)
			case "invalid key":
				err = os.WriteFile(config.KeyFile, []byte("private-fixture-must-not-be-logged"), 0o600)
			case "mismatched key":
				config.KeyFile = fixtureEnvironment(t)["ORIGIN_KEY_FILE"]
			}
			if err != nil {
				t.Fatal(err)
			}
			certificate, err := os.ReadFile(config.CertificateFile)
			if err != nil {
				t.Fatal(err)
			}
			key, err := os.ReadFile(config.KeyFile)
			if err != nil {
				t.Fatal(err)
			}
			_, parserErr := tls.X509KeyPair(certificate, key)
			if parserErr == nil {
				t.Fatal("expected invalid certificate/key fixture")
			}
			secret, err := config.Secret()
			cause := errors.Unwrap(err)
			if secret != nil || cause == nil || cause.Error() != parserErr.Error() ||
				!strings.Contains(err.Error(), "invalid serving certificate/key pair: "+parserErr.Error()) {
				t.Fatalf("TLS parser error was not preserved: %v", err)
			}
			if strings.Contains(err.Error(), string(key)) || strings.Contains(err.Error(), string(certificate)) {
				t.Fatal("TLS error disclosed certificate or private-key contents")
			}
		})
	}
}

func TestSecretRejectsUnreadableUnsafeOrInvalidFiles(t *testing.T) {
	for _, fault := range []string{"missing", "directory", "permissions", "oversize", "empty", "invalid key", "mismatch", "wrong SAN"} {
		t.Run(fault, func(t *testing.T) {
			env := fixtureEnvironment(t)
			config, err := FromEnv(func(key string) string { return env[key] })
			if err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "missing":
				config.KeyFile += ".absent"
			case "directory":
				config.KeyFile = t.TempDir()
			case "permissions":
				err = os.Chmod(config.KeyFile, 0o644)
			case "oversize":
				err = os.WriteFile(config.KeyFile, bytes.Repeat([]byte("x"), 1024*1024+1), 0o600)
			case "empty":
				err = os.WriteFile(config.KeyFile, nil, 0o600)
			case "invalid key":
				err = os.WriteFile(config.KeyFile, []byte("private-fixture-must-not-be-logged"), 0o600)
			case "mismatch":
				config.KeyFile = fixtureEnvironment(t)["ORIGIN_KEY_FILE"]
			case "wrong SAN":
				config.Hostname = "other.example.com"
			}
			if err != nil {
				t.Fatal(err)
			}
			if secret, err := config.Secret(); err == nil || secret != nil {
				t.Fatal("unsafe certificate/key input accepted")
			} else if strings.Contains(err.Error(), "private-fixture-must-not-be-logged") {
				t.Fatal("error disclosed private input")
			}
		})
	}
}
