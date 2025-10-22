package utils

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// ExtractPublicKeyFromPrivateKey extracts the public key from a private key PEM using OpenSSL.
// Accepts RSA or EC private keys in PEM format and returns the public key in PEM format.
func ExtractPublicKeyFromPrivateKey(ctx context.Context, privateKeyPEM string) (string, error) {
	if strings.TrimSpace(privateKeyPEM) == "" {
		return "", fmt.Errorf("privateKeyPEM is required")
	}

	// Create temp file for private key
	privFile, err := os.CreateTemp("", "private-key-*.pem")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file for private key: %w", err)
	}
	privPath := privFile.Name()
	defer func() {
		_ = os.Remove(privPath)
	}()

	if _, err := privFile.WriteString(privateKeyPEM); err != nil {
		_ = privFile.Close()
		return "", fmt.Errorf("failed to write private key: %w", err)
	}
	if err := privFile.Close(); err != nil {
		return "", fmt.Errorf("failed to close private key file: %w", err)
	}

	// Try RSA key first
	cmd := exec.CommandContext(ctx, "openssl", "rsa", "-in", privPath, "-pubout")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err == nil {
		// Successfully extracted RSA public key
		return stdout.String(), nil
	}

	// If RSA failed, try EC key
	cmd = exec.CommandContext(ctx, "openssl", "ec", "-in", privPath, "-pubout")
	stdout.Reset()
	stderr.Reset()
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("failed to extract public key (tried both RSA and EC): %w, stderr: %s", err, stderr.String())
	}

	return stdout.String(), nil
}

// GenerateJWKSJSONFromPEM accepts PEM public key content and returns JWKS JSON as text.
// Internally writes to a secure temp file only for the azwi invocation, then deletes it.
func GenerateJWKSJSONFromPEM(ctx context.Context, publicKeyPEM string) (string, error) {
	if strings.TrimSpace(publicKeyPEM) == "" {
		return "", fmt.Errorf("publicKeyPEM is required")
	}

	f, err := os.CreateTemp("", "azwi-pubkey-*.pem")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	tempPath := f.Name()
	defer func() {
		_ = os.Remove(tempPath)
	}()
	if _, err := f.WriteString(publicKeyPEM); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("failed to write temp key: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("failed to close temp key: %w", err)
	}

	cmd := exec.CommandContext(
		ctx,
		"azwi",
		"jwks",
		"--public-keys", tempPath,
	)
	// capture stdout as text
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("azwi jwks failed: %w", err)
	}
	return string(out), nil
}

// (removed duplicate GenerateJWKSTextFromKey)

// GenerateDiscoveryJSON constructs the OIDC discovery document text without calling azwi.
func GenerateDiscoveryJSON(issuerURL string) (string, error) {
	if issuerURL == "" {
		return "", fmt.Errorf("issuerURL is required")
	}
	// Ensure trailing slash on issuer
	if !strings.HasSuffix(issuerURL, "/") {
		issuerURL = issuerURL + "/"
	}
	jwksURI := issuerURL + "openid/v1/jwks"
	discovery := "{\n" +
		"  \"issuer\": \"" + issuerURL + "\",\n" +
		"  \"jwks_uri\": \"" + jwksURI + "\",\n" +
		"  \"response_types_supported\": [\n" +
		"    \"id_token\"\n" +
		"  ],\n" +
		"  \"subject_types_supported\": [\n" +
		"    \"public\"\n" +
		"  ],\n" +
		"  \"id_token_signing_alg_values_supported\": [\n" +
		"    \"RS256\"\n" +
		"  ]\n" +
		"}\n"
	return discovery, nil
}

// GetSASigningKey retrieves the service account signing key from the secret referenced in the Issuer CR.
// Returns the private key in PEM format.
func GetSASigningKey(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer) (string, error) {
	secretRef := issuer.Spec.ServiceAccountSigningKeySecretRef
	namespace := secretRef.Namespace
	if namespace == "" {
		namespace = issuer.Namespace
	}

	secret := &corev1.Secret{}
	key := client.ObjectKey{
		Namespace: namespace,
		Name:      secretRef.Name,
	}

	if err := k8sClient.Get(ctx, key, secret); err != nil {
		return "", fmt.Errorf("failed to get service account signing key secret: %w", err)
	}

	// Get the key from the secret data
	if keyData, exists := secret.Data[secretRef.Key]; exists {
		return string(keyData), nil
	}

	return "", fmt.Errorf("key %s not found in secret %s/%s", secretRef.Key, namespace, secretRef.Name)
}

// GenerateIssuerPublicKey fetches the SA signing key from the Issuer CR and generates the public key.
// Returns the public key in PEM format.
func GenerateIssuerPublicKey(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer) (string, error) {
	// Get the private key from secret
	privateKeyPEM, err := GetSASigningKey(ctx, k8sClient, issuer)
	if err != nil {
		return "", fmt.Errorf("failed to get SA signing key: %w", err)
	}

	// Extract public key from private key
	publicKeyPEM, err := ExtractPublicKeyFromPrivateKey(ctx, privateKeyPEM)
	if err != nil {
		return "", fmt.Errorf("failed to extract public key from private key: %w", err)
	}

	return publicKeyPEM, nil
}
