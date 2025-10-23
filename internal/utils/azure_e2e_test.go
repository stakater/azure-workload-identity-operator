package utils

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// Get absolute path to project root
	rootDir, err := os.Getwd()
	if err != nil {
		fmt.Printf("Fatal: failed to get working directory: %v\n", err)
		os.Exit(1)
	}
	// Navigate up from internal/utils to project root
	rootDir = rootDir + "/../.."

	envFile := rootDir + "/.env.test"
	setupScript := rootDir + "/scripts/setup-azure-env.sh"
	teardownScript := rootDir + "/scripts/teardown-azure-env.sh"

	// Setup: Create .env.test if it doesn't exist
	if _, err := os.Stat(envFile); os.IsNotExist(err) {
		fmt.Println("Setting up Azure test environment...")
		setupCmd := exec.Command("bash", setupScript, envFile)
		setupCmd.Stdout = os.Stdout
		setupCmd.Stderr = os.Stderr
		if err := setupCmd.Run(); err != nil {
			fmt.Printf("Fatal: setup script failed: %v\n", err)
			os.Exit(1)
		}
	}

	// Load env vars
	loadEnvIfExists(envFile)

	// Run tests
	exitCode := m.Run()

	// Teardown: Always clean up if .env.test exists
	if _, err := os.Stat(envFile); err == nil {
		fmt.Println("\nTearing down Azure test environment...")
		teardownCmd := exec.Command("bash", teardownScript, envFile)
		teardownCmd.Stdin = strings.NewReader("yes\nyes\nyes\n")
		teardownCmd.Stdout = os.Stdout
		teardownCmd.Stderr = os.Stderr
		if err := teardownCmd.Run(); err != nil {
			fmt.Printf("Warning: teardown script failed: %v\n", err)
		}
	}

	os.Exit(exitCode)
}

func loadEnvIfExists(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key, val := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			if os.Getenv(key) == "" {
				os.Setenv(key, val)
			}
		}
	}
}

// To run: go test ./internal/utils -run TestAzureE2E -v -timeout 10m
// To run with cleanup: CLEANUP_AFTER_TEST=true go test ./internal/utils -run TestAzureE2E -v -timeout 10m
func TestAzureE2E_Scenarios(t *testing.T) {
	tenant := os.Getenv("AZ_TENANT_ID")
	clientID := os.Getenv("AZ_CLIENT_ID")
	clientSecret := os.Getenv("AZ_CLIENT_SECRET")
	sub := os.Getenv("AZ_SUBSCRIPTION_ID")
	rg := os.Getenv("AZ_RESOURCE_GROUP")
	loc := os.Getenv("AZ_LOCATION")
	container := os.Getenv("AZ_CONTAINER")

	if tenant == "" || clientID == "" || clientSecret == "" || sub == "" || rg == "" || loc == "" {
		t.Skip("skipping e2e: run ./scripts/setup-azure-env.sh .env.test first")
	}

	if container == "" {
		container = "$web"
	}

	ctx := context.Background()
	client, err := NewAzureClient(tenant, clientID, clientSecret, sub)
	if err != nil {
		t.Fatalf("failed to create azure client: %v", err)
	}

	// ensure RG exists
	if err := client.CreateOrUpdateResourceGroupWithTags(ctx, rg, loc, "test-issuer", "default"); err != nil {
		t.Fatalf("create rg: %v", err)
	}

	// random storage account name (lowercase, alnum, 3-24)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	acct := "oidc" + hex.EncodeToString(b)

	t.Logf("=== Created Azure Resources ===")
	t.Logf("Resource Group: %s", rg)
	t.Logf("Location: %s", loc)
	t.Logf("Storage Account: %s", acct)
	t.Logf("Container: %s", container)
	t.Logf("Issuer URL: https://%s.blob.core.windows.net/%s/", acct, container)
	t.Logf("Discovery URL: https://%s.blob.core.windows.net/%s/.well-known/openid-configuration", acct, container)
	t.Logf("JWKS URL: https://%s.blob.core.windows.net/%s/openid/v1/jwks", acct, container)
	t.Logf("===============================")

	t.Run("fresh-create-and-upload", func(t *testing.T) {
		config := StorageConfig{
			StorageAccountName: acct,
			ResourceGroup:      rg,
			Location:           loc,
			BlobContainerName:  container,
			CreationPolicy:     CreationPolicyReplace,
		}

		if err := client.CreateStorageAccount(ctx, config, "test-issuer", "default"); err != nil {
			t.Fatalf("create storage: %v", err)
		}
		if err := client.CreateBlobContainer(ctx, rg, acct, container, "test-issuer", "default"); err != nil {
			t.Fatalf("create container: %v", err)
		}

		// upload discovery doc
		discovery := "{\n  \"issuer\": \"https://" + acct + ".blob.core.windows.net/" + container + "/\",\n  \"jwks_uri\": \"https://" + acct + ".blob.core.windows.net/" + container + "/openid/v1/jwks\",\n  \"response_types_supported\": [\n    \"id_token\"\n  ],\n  \"subject_types_supported\": [\n    \"public\"\n  ],\n  \"id_token_signing_alg_values_supported\": [\n    \"RS256\"\n  ]\n}\n"
		if err := client.UploadContentToBlob(ctx, rg, acct, container, ".well-known/openid-configuration", []byte(discovery)); err != nil {
			t.Fatalf("upload discovery: %v", err)
		}
		if err := client.UploadContentToBlob(ctx, rg, acct, container, "openid/v1/jwks", []byte("{\"keys\":[]}")); err != nil {
			t.Fatalf("upload jwks: %v", err)
		}

		// verify HTTP GET for discovery
		issuerURL := "https://" + acct + ".blob.core.windows.net/" + container + "/.well-known/openid-configuration"
		clientHTTP := &http.Client{Timeout: 30 * time.Second}
		resp, err := clientHTTP.Get(issuerURL)
		if err != nil {
			t.Fatalf("http get: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != 200 {
			t.Fatalf("unexpected status: got %d, want 200", resp.StatusCode)
		}

		// Validate discovery document content
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("failed to read response body: %v", err)
		}

		var discoveryDoc map[string]interface{}
		if err := json.Unmarshal(body, &discoveryDoc); err != nil {
			t.Fatalf("failed to parse discovery JSON: %v", err)
		}

		expectedIssuer := "https://" + acct + ".blob.core.windows.net/" + container + "/"
		if discoveryDoc["issuer"] != expectedIssuer {
			t.Errorf("issuer: got %v, want %v", discoveryDoc["issuer"], expectedIssuer)
		}

		expectedJWKS := "https://" + acct + ".blob.core.windows.net/" + container + "/openid/v1/jwks"
		if discoveryDoc["jwks_uri"] != expectedJWKS {
			t.Errorf("jwks_uri: got %v, want %v", discoveryDoc["jwks_uri"], expectedJWKS)
		}

		if discoveryDoc["subject_types_supported"] == nil {
			t.Error("subject_types_supported is missing")
		}

		if discoveryDoc["id_token_signing_alg_values_supported"] == nil {
			t.Error("id_token_signing_alg_values_supported is missing")
		}
	})

	t.Run("existing-update-override", func(t *testing.T) {
		config := StorageConfig{
			StorageAccountName: acct,
			ResourceGroup:      rg,
			Location:           loc,
			BlobContainerName:  container,
			CreationPolicy:     CreationPolicyOverride,
		}
		if err := client.CreateStorageAccount(ctx, config, "test-issuer", "default"); err != nil {
			t.Fatalf("update storage with override: %v", err)
		}
		if err := client.CreateBlobContainer(ctx, rg, acct, container, "test-issuer", "default"); err != nil {
			t.Fatalf("re-create container: %v", err)
		}
		if err := client.UploadContentToBlob(ctx, rg, acct, container, ".well-known/openid-configuration", []byte("{\"issuer\":\"https://override/\"}")); err != nil {
			t.Fatalf("re-upload discovery: %v", err)
		}
	})
}

func TestAzureE2E_ClientCredentials(t *testing.T) {
	tenant := os.Getenv("AZ_TENANT_ID")
	clientID := os.Getenv("AZ_CLIENT_ID")
	clientSecret := os.Getenv("AZ_CLIENT_SECRET")
	sub := os.Getenv("AZ_SUBSCRIPTION_ID")

	if tenant == "" || clientID == "" || clientSecret == "" || sub == "" {
		t.Skip("skipping: credentials not set")
	}

	ctx := context.Background()
	c, err := NewAzureClient(tenant, clientID, clientSecret, sub)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	// Verify auth works by listing resource groups
	pager := c.resourceGroupClient.NewListPager(nil)
	_, err = pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("failed to list resource groups: %v", err)
	}
}
