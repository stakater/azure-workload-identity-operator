package utils

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

const (
	ServiceAccountSigningKey = "SERVICE_ACCOUNT_SIGNING_KEY"
)

// JWKS represents a JSON Web Key Set
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// JWK represents a JSON Web Key
type JWK struct {
	Kty string `json:"kty"`         // Key type
	Use string `json:"use"`         // Public key use
	Kid string `json:"kid"`         // Key ID
	Alg string `json:"alg"`         // Algorithm
	N   string `json:"n,omitempty"` // RSA modulus
	E   string `json:"e,omitempty"` // RSA exponent
}

// ExtractPublicKeyFromPrivateKey extracts the public key from a private key PEM using native Go crypto libraries.
// Accepts RSA or EC private keys in PEM format and returns the public key in PEM format.
// This implementation does not require external tools like openssl, making it suitable for containerized environments.
func ExtractPublicKeyFromPrivateKey(ctx context.Context, privateKeyPEM string) (string, error) {
	if strings.TrimSpace(privateKeyPEM) == "" {
		return "", fmt.Errorf("privateKeyPEM is required")
	}

	// Decode the PEM block
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil {
		return "", fmt.Errorf("failed to decode PEM block")
	}

	var publicKey interface{}

	// Parse private key based on PEM block type
	switch block.Type {
	case "RSA PRIVATE KEY":
		// Parse RSA private key (PKCS1 format)
		privateKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse RSA private key (PKCS1): %w", err)
		}
		publicKey = &privateKey.PublicKey

	case "PRIVATE KEY":
		// Parse PKCS8 private key (supports both RSA and EC)
		privateKey, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse PKCS8 private key: %w", err)
		}

		// Extract public key based on key type
		switch key := privateKey.(type) {
		case *rsa.PrivateKey:
			publicKey = &key.PublicKey
		case *ecdsa.PrivateKey:
			publicKey = &key.PublicKey
		default:
			return "", fmt.Errorf("unsupported private key type in PKCS8 format: %T", key)
		}

	case "EC PRIVATE KEY":
		// Parse EC private key (SEC1 format)
		privateKey, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse EC private key (SEC1): %w", err)
		}
		publicKey = &privateKey.PublicKey

	default:
		return "", fmt.Errorf("unsupported PEM block type: %s (expected RSA PRIVATE KEY, PRIVATE KEY, or EC PRIVATE KEY)", block.Type)
	}

	// Marshal the public key to DER format
	publicKeyDER, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return "", fmt.Errorf("failed to marshal public key to DER: %w", err)
	}

	// Encode to PEM format
	publicKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: publicKeyDER,
	})

	return string(publicKeyPEM), nil
}

// GenerateJWKSJSONFromPEM accepts PEM public key content and returns JWKS JSON as text.
// This is a native Go implementation that doesn't require external azwi command.
func GenerateJWKSJSONFromPEM(ctx context.Context, publicKeyPEM string) (string, error) {
	if strings.TrimSpace(publicKeyPEM) == "" {
		return "", fmt.Errorf("publicKeyPEM is required")
	}

	// Parse the PEM-encoded public key
	block, _ := pem.Decode([]byte(publicKeyPEM))
	if block == nil {
		return "", fmt.Errorf("failed to decode PEM block")
	}

	var publicKey interface{}
	var err error

	// Parse the public key based on PEM block type
	switch block.Type {
	case "PUBLIC KEY":
		publicKey, err = x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse PKIX public key: %w", err)
		}
	case "RSA PUBLIC KEY":
		publicKey, err = x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("failed to parse PKCS1 public key: %w", err)
		}
	default:
		return "", fmt.Errorf("unsupported PEM block type: %s", block.Type)
	}

	// Convert to RSA public key
	rsaPublicKey, ok := publicKey.(*rsa.PublicKey)
	if !ok {
		return "", fmt.Errorf("public key is not RSA")
	}

	// Generate JWKS
	jwks, err := generateJWKSFromRSAKey(rsaPublicKey)
	if err != nil {
		return "", fmt.Errorf("failed to generate JWKS: %w", err)
	}

	// Convert to JSON
	jsonBytes, err := json.MarshalIndent(jwks, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal JWKS to JSON: %w", err)
	}

	return string(jsonBytes), nil
}

// generateJWKSFromRSAKey creates a JWKS from an RSA public key
func generateJWKSFromRSAKey(publicKey *rsa.PublicKey) (*JWKS, error) {
	// Encode the modulus (n) and exponent (e) in base64url encoding
	nBytes := publicKey.N.Bytes()

	// Convert exponent to big.Int first, then to bytes
	eBig := big.NewInt(int64(publicKey.E))
	eBytes := eBig.Bytes()

	// Ensure we have the right number of bytes for base64url encoding
	nEncoded := base64.RawURLEncoding.EncodeToString(nBytes)
	eEncoded := base64.RawURLEncoding.EncodeToString(eBytes)

	// Generate a key ID (kid) - Kubernetes uses base64url-encoded SHA-256 hash of the public key's DER encoding
	// Marshal the public key to DER format
	publicKeyDER, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal public key to DER: %w", err)
	}
	// Compute SHA-256 hash
	hash := sha256.Sum256(publicKeyDER)
	// Base64url encode the full hash (Kubernetes uses the full 32-byte hash)
	kid := base64.RawURLEncoding.EncodeToString(hash[:])

	jwk := JWK{
		Kty: "RSA",
		Use: "sig",
		Kid: kid,
		Alg: "RS256",
		N:   nEncoded,
		E:   eEncoded,
	}

	return &JWKS{
		Keys: []JWK{jwk},
	}, nil
}

// (removed duplicate GenerateJWKSTextFromKey)

// GenerateDiscoveryJSON constructs the OIDC discovery document text without calling azwi.
func GenerateDiscoveryJSON(issuerURL string) (string, error) {
	if issuerURL == "" {
		return "", fmt.Errorf("issuerURL is required")
	}
	// Remove trailing slash per OIDC best practice (RFC 8414)
	issuerURL = strings.TrimSuffix(issuerURL, "/")
	jwksURI := issuerURL + "/openid/v1/jwks"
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

// GetSASigningKey retrieves the service account signing key from the provided IssuerConfig.
// Returns the private key in PEM format.
// Note: Prefer passing IssuerConfig directly rather than calling this function.
func GetSASigningKey(config *IssuerConfig) string {
	return config.SigningKey
}

// GenerateIssuerPublicKey generates the public key from the private signing key in IssuerConfig.
// Returns the public key in PEM format.
func GenerateIssuerPublicKey(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer) (string, error) {
	serets := &corev1.Secret{}
	if err := k8sClient.Get(ctx, types.NamespacedName{Name: issuer.Spec.ServiceAccountSigningSecret.SecretName, Namespace: issuer.Spec.ServiceAccountSigningSecret.Namespace}, serets); err != nil {
		return "", fmt.Errorf("failed to get secret %s in namespace %s: %w", issuer.Spec.ServiceAccountSigningSecret.SecretName, issuer.Spec.ServiceAccountSigningSecret.Namespace, err)
	}

	signingKeyKey := getKeyFromMappings(issuer.Spec.ServiceAccountSigningSecret.KeyMappings, ServiceAccountSigningKey)
	privateKeyPEM, exists := serets.Data[signingKeyKey]
	if !exists {
		return "", fmt.Errorf("signing key %s not found in secret %s", signingKeyKey, issuer.Spec.ServiceAccountSigningSecret.SecretName)
	}

	// Extract public key from private key
	publicKeyPEM, err := ExtractPublicKeyFromPrivateKey(ctx, string(privateKeyPEM))
	if err != nil {
		return "", fmt.Errorf("failed to extract public key from private key: %w", err)
	}

	return publicKeyPEM, nil
}
