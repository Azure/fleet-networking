/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package origintls

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/common/origintls"
)

const secretName = "origin-serving-tls"

type SecretConfig struct {
	Namespace, Hostname, ChainFile, KeyFile string
}

func SecretFromEnv(getenv func(string) string) (SecretConfig, error) {
	c := SecretConfig{Namespace: getenv("ORIGIN_TLS_NAMESPACE"), Hostname: getenv("ORIGIN_TLS_HOSTNAME"),
		ChainFile: getenv("ORIGIN_CERT_CHAIN_FILE"), KeyFile: getenv("ORIGIN_KEY_FILE")}
	if !strings.HasPrefix(c.Namespace, "https-proof-") || c.Namespace == "https-proof-" ||
		len(validation.IsDNS1123Label(c.Namespace)) != 0 {
		return c, fmt.Errorf("ORIGIN_TLS_NAMESPACE must be a fresh https-proof-* namespace")
	}
	if origintls.ValidateHostname(c.Hostname) != nil {
		return c, fmt.Errorf("ORIGIN_TLS_HOSTNAME must be a precise DNS identity")
	}
	if c.ChainFile == "" || c.KeyFile == "" {
		return c, fmt.Errorf("ORIGIN_CERT_CHAIN_FILE and ORIGIN_KEY_FILE are required")
	}
	return c, nil
}

func (c SecretConfig) Secret() (*corev1.Secret, error) {
	chain, err := os.ReadFile(c.ChainFile)
	if err != nil {
		return nil, fmt.Errorf("read origin certificate: %w", err)
	}
	key, err := os.ReadFile(c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("read origin private key: %w", err)
	}
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return nil, fmt.Errorf("invalid origin certificate and private key: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("invalid origin certificate: %w", err)
	}
	if err := leaf.VerifyHostname(c.Hostname); err != nil {
		return nil, fmt.Errorf("origin certificate hostname mismatch: %w", err)
	}
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: c.Namespace},
		Type: corev1.SecretTypeTLS, Data: map[string][]byte{corev1.TLSCertKey: chain, corev1.TLSPrivateKeyKey: key}}, nil
}

func (c SecretConfig) Configure(deployment *appsv1.Deployment) error {
	if len(deployment.Spec.Template.Spec.Containers) != 1 {
		return fmt.Errorf("TLS fixture requires exactly one application container")
	}
	deployment.Namespace = c.Namespace
	pod := &deployment.Spec.Template.Spec
	pod.AutomountServiceAccountToken = ptr.To(false)
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: "tls", VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: secretName, DefaultMode: ptr.To[int32](0400)},
	}})
	pod.Containers[0].VolumeMounts = append(pod.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "tls", MountPath: "/tls", ReadOnly: true})
	pod.Containers[0].Env = append(pod.Containers[0].Env, corev1.EnvVar{Name: "ORIGIN_TLS_HOSTNAME", Value: c.Hostname})
	return nil
}
