package utils

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateDiscoveryJSON(t *testing.T) {
	issuer := "https://acct.blob.core.windows.net/container"

	doc, err := GenerateDiscoveryJSON(issuer)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Print discovery document
	t.Logf("Discovery JSON:\n%s", doc)

	if !strings.Contains(doc, "\"issuer\": \"https://acct.blob.core.windows.net/container/\"") {
		t.Fatalf("issuer missing or without trailing slash in doc: %s", doc)
	}
	if !strings.Contains(doc, "\"jwks_uri\": \"https://acct.blob.core.windows.net/container/openid/v1/jwks\"") {
		t.Fatalf("jwks_uri missing or incorrect in doc: %s", doc)
	}
	if !strings.Contains(doc, "\"id_token_signing_alg_values_supported\":") {
		t.Fatalf("expected id_token_signing_alg_values_supported in doc: %s", doc)
	}
}

func TestGenerateJWKSJSONFromPEM_UsesAzwiOnPath(t *testing.T) {
	// Create a temp dir to host a fake azwi
	tmpDir := t.TempDir()
	fake := filepath.Join(tmpDir, "azwi")

	// Fake azwi that outputs deterministic JWKS JSON
	const jwksOut = `{"keys":[{"kty":"RSA","alg":"RS256","use":"sig"}]}`
	script := "#!/bin/sh\n" +
		"# ignore args, just output deterministic JWKS\n" +
		"echo '" + jwksOut + "'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatalf("failed to write fake azwi: %v", err)
	}

	// Prepend temp dir to PATH
	origPath := os.Getenv("PATH")
	os.Setenv("PATH", tmpDir+string(os.PathListSeparator)+origPath)
	defer os.Setenv("PATH", origPath)

	// Call with a dummy PEM string
	ctx := context.Background()
	pub := "-----BEGIN PUBLIC KEY-----\nMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAv\n-----END PUBLIC KEY-----\n"

	out, err := GenerateJWKSJSONFromPEM(ctx, pub)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Print JWKS
	t.Logf("JWKS JSON:\n%s", out)

	if strings.TrimSpace(out) != jwksOut {
		t.Fatalf("unexpected jwks output. got=%q want=%q", out, jwksOut)
	}
}
