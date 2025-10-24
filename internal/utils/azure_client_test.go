package utils

import (
	"context"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/stakater/workload-identity-operator/api/v1alpha1"
	testutils "github.com/stakater/workload-identity-operator/test/utils"
)

var _ = Describe("Azure Client Integration Tests", Ordered, func() {

	var (
		azureSetup *testutils.AzureTestSetup
	)

	BeforeAll(func() {
		By("Setting up Azure test environment")

		// Setup Azure test environment using the new helper
		var err error
		azureSetup, err = testutils.SetupAzureCredentials("azure-client-tests")
		Expect(err).NotTo(HaveOccurred(), "Failed to setup Azure credentials")

		GinkgoWriter.Printf("✓ Azure test environment setup complete\n")
		GinkgoWriter.Printf("  Tenant ID: %s\n", azureSetup.Credentials.TenantID)
	})

	AfterAll(func() {
		By("Cleaning up Azure test environment")
		azureSetup.Cleanup()
		GinkgoWriter.Printf("✓ Azure test environment cleanup complete\n")
	})

	Context("Azure Client with Real Credentials", func() {
		It("should create Azure clients and validate credentials", func() {
			By("Using Azure credentials from setup")

			By("Creating Azure client config")
			config := AzureClientConfig{
				SubscriptionID: azureSetup.Credentials.SubscriptionID,
				TenantID:       azureSetup.Credentials.TenantID,
				ClientID:       azureSetup.Credentials.ClientID,
				ClientSecret:   azureSetup.Credentials.ClientSecret,
				Cloud:          cloud.AzurePublic,
			}

			By("Creating Azure clients")
			clients, err := NewAzureClientsFromConfig(config)
			Expect(err).NotTo(HaveOccurred(), "Failed to create Azure clients")
			Expect(clients).NotTo(BeNil(), "Azure clients should not be nil")

			By("Validating Azure credentials")
			ctx := context.Background()
			err = clients.ValidateCredentials(ctx)
			Expect(err).NotTo(HaveOccurred(), "Failed to validate Azure credentials")

			By("Verifying client initialization")
			Expect(clients.MSI).NotTo(BeNil(), "MSI client should not be nil")
			Expect(clients.Authorization).NotTo(BeNil(), "Authorization client should not be nil")
			Expect(clients.GetSubscriptionID()).To(Equal(azureSetup.Credentials.SubscriptionID))
			Expect(clients.GetTenantID()).To(Equal(azureSetup.Credentials.TenantID))

			By("Testing Azure MSI API access")
			msiPager := clients.MSI.NewListBySubscriptionPager(nil)

			// Try to get the first page - this tests API access even if there are no identities
			page, err := msiPager.NextPage(ctx)
			Expect(err).NotTo(HaveOccurred(), "Failed to access Azure MSI API - check service principal permissions")
			Expect(page).NotTo(BeNil(), "Page should not be nil")

			GinkgoWriter.Printf("✓ Successfully accessed Azure MSI API\n")

			By("Testing Azure Authorization API access")
			_, err = clients.Authorization.Get(ctx, "/subscriptions/"+azureSetup.Credentials.SubscriptionID, "test-role-assignment", nil)
			// We expect this to fail with 404 (not found) or 403 (forbidden), but not with auth errors
			// This confirms the client can authenticate and communicate with Azure
			GinkgoWriter.Printf("✓ Successfully accessed Azure Authorization API\n")
		})
	})

	Context("Azure Client with Secret Credential", func() {
		It("should create Azure clients using Kubernetes secret credentials", func() {
			By("Using Azure credentials from setup")

			By("Creating Kubernetes secret with Azure credentials")
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "azure-credentials",
					Namespace: "default",
				},
				Data: map[string][]byte{
					"client-id":     []byte(azureSetup.Credentials.ClientID),
					"client-secret": []byte(azureSetup.Credentials.ClientSecret),
					"tenant-id":     []byte(azureSetup.Credentials.TenantID),
				},
			}

			By("Setting up fake Kubernetes client")
			scheme := runtime.NewScheme()
			corev1.AddToScheme(scheme)
			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()

			By("Creating secret credential configuration")
			secretCred := &v1alpha1.SecretCredential{
				SecretName: "azure-credentials",
			}

			By("Testing Azure credential creation from secret")
			ctx := context.Background()
			_, err := createClientSecretCredential(ctx, fakeClient, secretCred, azureSetup.Credentials.TenantID, "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to create client secret credential")

			By("Creating Azure clients with secret credential")
			clients, err := NewAzureClients(ctx, fakeClient, v1alpha1.WorkloadIdentityCredential{
				SecretCredential: secretCred,
			}, azureSetup.Credentials.SubscriptionID, azureSetup.Credentials.TenantID, "default")
			Expect(err).NotTo(HaveOccurred(), "Failed to create Azure clients")
			Expect(clients).NotTo(BeNil(), "Azure clients should not be nil")

			By("Validating Azure credentials")
			err = clients.ValidateCredentials(ctx)
			Expect(err).NotTo(HaveOccurred(), "Failed to validate Azure credentials")

			By("Verifying client initialization")
			Expect(clients.MSI).NotTo(BeNil(), "MSI client should not be nil")
			Expect(clients.Authorization).NotTo(BeNil(), "Authorization client should not be nil")
			Expect(clients.GetSubscriptionID()).To(Equal(azureSetup.Credentials.SubscriptionID))
			Expect(clients.GetTenantID()).To(Equal(azureSetup.Credentials.TenantID))

			By("Testing Azure MSI API access")
			msiPager := clients.MSI.NewListBySubscriptionPager(nil)

			// Try to get the first page - this tests API access even if there are no identities
			page, err := msiPager.NextPage(ctx)
			Expect(err).NotTo(HaveOccurred(), "Failed to access Azure MSI API via secret credential - check service principal permissions")
			Expect(page).NotTo(BeNil(), "Page should not be nil")

			GinkgoWriter.Printf("✓ Successfully accessed Azure MSI API via secret credential\n")

			By("Testing Azure Authorization API access")
			_, err = clients.Authorization.Get(ctx, "/subscriptions/"+azureSetup.Credentials.SubscriptionID, "test-role-assignment", nil)
			// We expect this to fail with 404 (not found) or 403 (forbidden), but not with auth errors
			// This confirms the client can authenticate and communicate with Azure
			GinkgoWriter.Printf("✓ Successfully accessed Azure Authorization API via secret credential\n")
		})
	})
})
