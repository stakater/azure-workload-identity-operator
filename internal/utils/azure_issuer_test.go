package utils

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	testutils "github.com/stakater/workload-identity-operator/test/utils"
)

var _ = Describe("Azure OIDC E2E Tests", Ordered, func() {

	var (
		azureSetup *testutils.AzureTestSetup
	)

	BeforeAll(func() {
		By("Setting up Azure test environment")

		// Setup Azure test environment using the new helper
		var err error
		azureSetup, err = testutils.SetupAzureCredentials("azure-issuer-tests")
		Expect(err).NotTo(HaveOccurred(), "Failed to setup Azure credentials")

		// Create Azure client using the credentials
		azureClient, err := NewAzureClient(
			azureSetup.Credentials.TenantID,
			azureSetup.Credentials.ClientID,
			azureSetup.Credentials.ClientSecret,
			azureSetup.Credentials.SubscriptionID,
		)
		Expect(err).NotTo(HaveOccurred(), "Failed to create Azure client")

		// Store the client in the setup for use in tests
		azureSetup.Client = azureClient
	})

	AfterAll(func() {
		By("Cleaning up Azure test environment")
		azureSetup.Cleanup()
	})

	Context("Azure E2E Scenarios", Ordered, func() {

		var (
			acct string
		)

		BeforeAll(func() {
			By("Creating resource group for OIDC tests")
			ctx := context.Background()
			err := azureSetup.Client.(*AzureClient).CreateOrUpdateResourceGroupWithTags(ctx, azureSetup.Credentials.ResourceGroup, azureSetup.Credentials.Location, "test-issuer", "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to create resource group")
		})

		It("should create fresh storage account and upload OIDC documents", func() {
			ctx := context.Background()

			By("Generating unique storage account name")
			acct = fmt.Sprintf("oidcissuer%s", time.Now().Format("20060102150405"))

			By("Creating storage account configuration")
			container := azureSetup.Credentials.Container
			if container == "" {
				container = "$web"
			}
			config := StorageConfig{
				StorageAccountName: acct,
				ResourceGroup:      azureSetup.Credentials.ResourceGroup,
				Location:           azureSetup.Credentials.Location,
				BlobContainerName:  container,
				CreationPolicy:     CreationPolicyReplace,
			}

			By("Creating storage account")
			azureClient := azureSetup.Client.(*AzureClient)
			err := azureClient.CreateStorageAccount(ctx, config, "test-issuer", "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to create storage account")

			By("Creating blob container")
			err = azureClient.CreateBlobContainer(ctx, azureSetup.Credentials.ResourceGroup, acct, container, "test-issuer", "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to create container")

			By("Uploading discovery document")
			discovery := "{\n  \"issuer\": \"https://" + acct + ".blob.core.windows.net/" + container + "/\",\n  \"jwks_uri\": \"https://" + acct + ".blob.core.windows.net/" + container + "/openid/v1/jwks\",\n  \"response_types_supported\": [\n    \"id_token\"\n  ],\n  \"subject_types_supported\": [\n    \"public\"\n  ],\n  \"id_token_signing_alg_values_supported\": [\n    \"RS256\"\n  ]\n}\n"
			err = azureClient.UploadContentToBlob(ctx, azureSetup.Credentials.ResourceGroup, acct, container, ".well-known/openid-configuration", []byte(discovery))
			Expect(err).NotTo(HaveOccurred(), "Failed to upload discovery document")

			By("Uploading JWKS document")
			err = azureClient.UploadContentToBlob(ctx, azureSetup.Credentials.ResourceGroup, acct, container, "openid/v1/jwks", []byte("{\"keys\":[]}"))
			Expect(err).NotTo(HaveOccurred(), "Failed to upload JWKS document")

			By("Verifying HTTP GET for discovery document")
			issuerURL := "https://" + acct + ".blob.core.windows.net/" + container + "/.well-known/openid-configuration"
			clientHTTP := &http.Client{Timeout: 30 * time.Second}
			resp, err := clientHTTP.Get(issuerURL)
			Expect(err).NotTo(HaveOccurred(), "Failed to GET discovery document")
			defer resp.Body.Close()

			Expect(resp.StatusCode).To(Equal(200), "Discovery document should return 200 status")

			By("Validating discovery document content")
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred(), "Failed to read response body")

			var discoveryDoc map[string]interface{}
			err = json.Unmarshal(body, &discoveryDoc)
			Expect(err).NotTo(HaveOccurred(), "Failed to parse discovery JSON")

			expectedIssuer := "https://" + acct + ".blob.core.windows.net/" + container + "/"
			Expect(discoveryDoc["issuer"]).To(Equal(expectedIssuer), "Issuer should match expected value")

			expectedJWKS := "https://" + acct + ".blob.core.windows.net/" + container + "/openid/v1/jwks"
			Expect(discoveryDoc["jwks_uri"]).To(Equal(expectedJWKS), "JWKS URI should match expected value")

			Expect(discoveryDoc["subject_types_supported"]).NotTo(BeNil(), "subject_types_supported should be present")
			Expect(discoveryDoc["id_token_signing_alg_values_supported"]).NotTo(BeNil(), "id_token_signing_alg_values_supported should be present")

			GinkgoWriter.Printf("✓ Successfully created and validated OIDC discovery document\n")
		})

		It("should update existing storage account with override policy", func() {
			ctx := context.Background()

			By("Using existing storage account from previous test")
			Expect(acct).NotTo(BeEmpty(), "Storage account name should be set from previous test")

			By("Creating storage account configuration with override policy")
			container := azureSetup.Credentials.Container
			if container == "" {
				container = "$web"
			}
			config := StorageConfig{
				StorageAccountName: acct,
				ResourceGroup:      azureSetup.Credentials.ResourceGroup,
				Location:           azureSetup.Credentials.Location,
				BlobContainerName:  container,
				CreationPolicy:     CreationPolicyOverride,
			}

			By("Updating storage account with override policy")
			azureClient := azureSetup.Client.(*AzureClient)
			err := azureClient.CreateStorageAccount(ctx, config, "test-issuer", "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to update storage with override")

			By("Re-creating blob container")
			err = azureClient.CreateBlobContainer(ctx, azureSetup.Credentials.ResourceGroup, acct, container, "test-issuer", "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to re-create container")

			By("Re-uploading discovery document with override content")
			err = azureClient.UploadContentToBlob(ctx, azureSetup.Credentials.ResourceGroup, acct, container, ".well-known/openid-configuration", []byte("{\"issuer\":\"https://override/\"}"))
			Expect(err).NotTo(HaveOccurred(), "Failed to re-upload discovery")

			GinkgoWriter.Printf("✓ Successfully updated storage account with override policy\n")
		})
	})

	Context("Azure Client Credentials", func() {
		It("should authenticate and list resource groups", func() {
			By("Using Azure client from setup")

			By("Verifying authentication by creating a test resource group")
			ctx := context.Background()
			testRGName := fmt.Sprintf("test-list-%d", time.Now().Unix())
			azureClient := azureSetup.Client.(*AzureClient)
			err := azureClient.CreateOrUpdateResourceGroupWithTags(ctx, testRGName, "eastus", "test", "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to create test resource group")

			// Clean up the test resource group
			defer func() {
				_ = azureClient.DeleteResourceGroup(ctx, testRGName)
			}()

			GinkgoWriter.Printf("✓ Successfully authenticated and accessed Azure resources\n")
		})
	})
})
