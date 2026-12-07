/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package origintls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

func TestSecretFixture(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "origin.example.com"},
		DNSNames: []string{"origin.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	chainPath, keyPath := filepath.Join(dir, "chain"), filepath.Join(dir, "key")
	for path, data := range map[string][]byte{
		chainPath: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyPath:   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	values := map[string]string{"ORIGIN_TLS_NAMESPACE": "https-proof-test", "ORIGIN_TLS_HOSTNAME": "origin.example.com",
		"ORIGIN_CERT_CHAIN_FILE": chainPath, "ORIGIN_KEY_FILE": keyPath}
	config, err := SecretFromEnv(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	secret, err := config.Secret()
	if err != nil || secret.Type != corev1.SecretTypeTLS || len(secret.Data[corev1.TLSPrivateKeyKey]) == 0 {
		t.Fatalf("valid secret rejected: %v", err)
	}
	deployment := &appsv1.Deployment{}
	deployment.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app"}}
	if err := config.Configure(deployment); err != nil {
		t.Fatal(err)
	}
	volume := deployment.Spec.Template.Spec.Volumes[0]
	if volume.Secret == nil || volume.Secret.SecretName != secret.Name || ptr.Deref(volume.Secret.DefaultMode, 0) != 0400 ||
		!deployment.Spec.Template.Spec.Containers[0].VolumeMounts[0].ReadOnly {
		t.Fatal("secret must be mounted read-only with restricted permissions")
	}
	config.Hostname = "other.example.com"
	if _, err := config.Secret(); err == nil {
		t.Fatal("mismatched hostname accepted")
	}
	config.KeyFile = filepath.Join(dir, "missing")
	if _, err := config.Secret(); err == nil {
		t.Fatal("missing private key accepted")
	}
}
