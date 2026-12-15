/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

// Package origintls configures member application TLS Secret fixtures.
package origintls

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/common/origintls"
)

const servingSecret = "origin-serving-tls"

// Config contains identifiers and protected file paths, never inline key material.
type Config struct {
	Namespace, Hostname, CertificateFile, KeyFile string
}

// FromEnv configures the member-only Secret fixture.
func FromEnv(getenv func(string) string) (Config, error) {
	config := Config{
		Namespace: getenv("ORIGIN_TLS_NAMESPACE"), Hostname: getenv("ORIGIN_TLS_HOSTNAME"),
		CertificateFile: getenv("ORIGIN_CERT_CHAIN_FILE"), KeyFile: getenv("ORIGIN_KEY_FILE"),
	}
	if err := config.validate(); err != nil {
		return Config{}, err
	}
	return config, nil
}

func (c Config) validate() error {
	if !strings.HasPrefix(c.Namespace, "https-proof-") || c.Namespace == "https-proof-" ||
		len(validation.IsDNS1123Label(c.Namespace)) != 0 {
		return fmt.Errorf("ORIGIN_TLS_NAMESPACE must be a fresh https-proof-* namespace")
	}
	if origintls.ValidateHostname(c.Hostname) != nil {
		return fmt.Errorf("ORIGIN_TLS_HOSTNAME must be a precise DNS identity")
	}
	if !filepath.IsAbs(c.CertificateFile) || !filepath.IsAbs(c.KeyFile) {
		return fmt.Errorf("ORIGIN_CERT_CHAIN_FILE and ORIGIN_KEY_FILE must be absolute protected file paths")
	}
	return nil
}

// Secret loads the key pair for creation only in fresh member namespaces.
func (c Config) Secret() (*corev1.Secret, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	certificate, err := readProtectedFile(c.CertificateFile)
	if err != nil {
		return nil, fmt.Errorf("read certificate chain: %w", err)
	}
	key, err := readProtectedFile(c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("read serving key: %w", err)
	}
	pair, err := tls.X509KeyPair(certificate, key)
	if err != nil {
		return nil, fmt.Errorf("invalid serving certificate/key pair: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.VerifyHostname(c.Hostname) != nil {
		return nil, fmt.Errorf("serving certificate must cover ORIGIN_TLS_HOSTNAME")
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: c.Namespace, Name: servingSecret},
		Type:       corev1.SecretTypeTLS, Immutable: ptr.To(true),
		Data: map[string][]byte{corev1.TLSCertKey: certificate, corev1.TLSPrivateKeyKey: key},
	}, nil
}

func readProtectedFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	const maxSize = 1024 * 1024
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > maxSize {
		return nil, fmt.Errorf("expected a regular owner-only file of at most 1 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxSize {
		return nil, fmt.Errorf("certificate/key file is empty or exceeds 1 MiB")
	}
	return data, nil
}

// Configure mounts only the member Secret, without Azure or Kubernetes API tokens.
func (c Config) Configure(deployment *appsv1.Deployment) error {
	if err := c.validate(); err != nil {
		return err
	}
	if len(deployment.Spec.Template.Spec.Containers) != 1 {
		return fmt.Errorf("TLS fixture requires exactly one application container")
	}
	deployment.Namespace = c.Namespace
	pod := &deployment.Spec.Template.Spec
	pod.ServiceAccountName, pod.AutomountServiceAccountToken = "", ptr.To(false)
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: "tls", VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: servingSecret, DefaultMode: ptr.To[int32](0o400)},
	}})
	pod.Containers[0].VolumeMounts = append(pod.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "tls", MountPath: "/tls", ReadOnly: true})
	pod.Containers[0].Env = append(pod.Containers[0].Env, corev1.EnvVar{Name: "ORIGIN_TLS_HOSTNAME", Value: c.Hostname})
	return nil
}
