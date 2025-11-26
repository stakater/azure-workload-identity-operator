package utils

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Issuer Utils", func() {
	Context("Discovery JSON Generation", func() {
		It("should generate valid discovery document", func() {
			By("Creating issuer URL")
			issuer := "https://acct.blob.core.windows.net/container"

			By("Generating discovery JSON")
			doc, err := GenerateDiscoveryJSON(issuer)
			Expect(err).NotTo(HaveOccurred(), "Failed to generate discovery JSON")

			By("Validating discovery document content")
			GinkgoWriter.Printf("Discovery JSON:\n%s\n", doc)

			Expect(doc).To(ContainSubstring("\"issuer\": \"https://acct.blob.core.windows.net/container\""),
				"issuer should be present without trailing slash")
			Expect(doc).To(ContainSubstring("\"jwks_uri\": \"https://acct.blob.core.windows.net/container/openid/v1/jwks\""),
				"jwks_uri should be present and correct")
			Expect(doc).To(ContainSubstring("\"id_token_signing_alg_values_supported\":"),
				"id_token_signing_alg_values_supported should be present")
		})
	})

	Context("JWKS JSON Generation", func() {
		It("should generate JWKS using azwi on PATH", func() {
			By("Creating temporary directory for fake azwi")
			tmpDir, err := os.MkdirTemp("", "azwi-test")
			Expect(err).NotTo(HaveOccurred(), "Failed to create temp directory")
			defer func() {
				_ = os.RemoveAll(tmpDir)
			}()

			fake := filepath.Join(tmpDir, "azwi")

			By("Creating fake azwi script")
			const jwksOut = `{"keys":[{"kty":"RSA","alg":"RS256","use":"sig"}]}`
			script := "#!/bin/sh\n" +
				"# ignore args, just output deterministic JWKS\n" +
				"echo '" + jwksOut + "'\n"

			err = os.WriteFile(fake, []byte(script), 0o755)
			Expect(err).NotTo(HaveOccurred(), "Failed to write fake azwi script")

			By("Setting up PATH to use fake azwi")
			origPath := os.Getenv("PATH")
			err = os.Setenv("PATH", tmpDir+string(os.PathListSeparator)+origPath)
			Expect(err).NotTo(HaveOccurred(), "Failed to set PATH")
			defer func() {
				_ = os.Setenv("PATH", origPath)
			}()

			By("Generating JWKS from PEM")
			ctx := context.Background()
			// Generate a proper RSA public key for testing
			priv, err := rsa.GenerateKey(rand.Reader, 2048)
			Expect(err).NotTo(HaveOccurred(), "Failed to generate RSA key")

			pubKeyBytes, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
			Expect(err).NotTo(HaveOccurred(), "Failed to marshal public key")

			pubKeyPEM := pem.EncodeToMemory(&pem.Block{
				Type:  "PUBLIC KEY",
				Bytes: pubKeyBytes,
			})

			pub := string(pubKeyPEM)

			out, err := GenerateJWKSJSONFromPEM(ctx, pub)
			Expect(err).NotTo(HaveOccurred(), "Failed to generate JWKS from PEM")

			By("Validating JWKS output")
			GinkgoWriter.Printf("JWKS JSON:\n%s\n", out)

			// Parse the JWKS JSON to validate structure
			var jwks map[string]interface{}
			err = json.Unmarshal([]byte(out), &jwks)
			Expect(err).NotTo(HaveOccurred(), "JWKS should be valid JSON")

			// Validate that it has the expected structure
			Expect(jwks).To(HaveKey("keys"), "JWKS should have 'keys' field")
			keys, ok := jwks["keys"].([]interface{})
			Expect(ok).To(BeTrue(), "Keys should be an array")
			Expect(keys).ToNot(BeEmpty(), "Should have at least one key")

			// Validate the first key has required fields
			key, ok := keys[0].(map[string]interface{})
			Expect(ok).To(BeTrue(), "Key should be an object")
			Expect(key).To(HaveKey("kty"), "Key should have 'kty' field")
			Expect(key).To(HaveKey("alg"), "Key should have 'alg' field")
			Expect(key).To(HaveKey("use"), "Key should have 'use' field")
			Expect(key["kty"]).To(Equal("RSA"), "Key type should be RSA")
			Expect(key["alg"]).To(Equal("RS256"), "Algorithm should be RS256")
			Expect(key["use"]).To(Equal("sig"), "Use should be sig")
		})
	})
})
