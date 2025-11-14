package utils

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stakater/workload-identity-operator/api/v1alpha1"
	testutils "github.com/stakater/workload-identity-operator/test/utils"
)

type testResources struct {
	Apps            map[string]string // app name -> app ID
	SPs             map[string]string // app ID -> SP object ID
	RoleAssignments []roleAssignment
	Namespaces      []string
}

type roleAssignment struct {
	SPObjectID string
	Scope      string
}

var (
	cluster   *testutils.LocalClusterSetup
	ns        = "workload-identity-test"
	sa        = "wi-test-sa"
	resources *testResources
)

type suiteState struct {
	cluster   *testutils.LocalClusterSetup
	resources *testResources
}

var fallback suiteState

var _ = BeforeSuite(func() {
	By("Setting up local kind cluster with Azure issuer")
	var err error
	cluster, err = testutils.SetupLocalCluster("azure-client-sa-test")
	Expect(err).NotTo(HaveOccurred(), "Failed to setup local cluster")
	Expect(cluster).NotTo(BeNil(), "Cluster should not be nil")
	GinkgoWriter.Printf("✓ Local cluster setup complete\n")

	resources = &testResources{
		Apps:            make(map[string]string),
		SPs:             make(map[string]string),
		RoleAssignments: []roleAssignment{},
		Namespaces:      []string{},
	}
	fallback.cluster = cluster
	fallback.resources = resources
})

func cleanup(cl *testutils.LocalClusterSetup, res *testResources) {
	By("Cleaning up tracked Azure resources")
	if res == nil {
		return
	}

	// Delete role assignments first (before deleting SPs)
	for _, ra := range res.RoleAssignments {
		if ra.SPObjectID != "" {
			idsOut, err := testutils.RunCmd("az", "role", "assignment", "list", "--assignee", ra.SPObjectID, "--scope", ra.Scope, "--query", "[].id", "-o", "tsv")
			Expect(err).NotTo(HaveOccurred())
			for _, id := range strings.Split(strings.TrimSpace(idsOut), "\n") {
				if id != "" {
					_, delErr := testutils.RunCmd("az", "role", "assignment", "delete", "--ids", id)
					Expect(delErr).NotTo(HaveOccurred())
				}
			}
		}
	}

	// Delete apps
	var deletedAppIDs []string
	for appName, appID := range res.Apps {
		if appID != "" {
			_, err := testutils.RunCmd("az", "ad", "app", "delete", "--id", appID)
			Expect(err).NotTo(HaveOccurred())
			deletedAppIDs = append(deletedAppIDs, appID)
			GinkgoWriter.Printf("Deleted app: %s (%s)\n", appName, appID)
		}
	}

	// Permanently delete apps from recycle bin
	for _, appID := range deletedAppIDs {
		cmd := fmt.Sprintf("az rest --method GET --url 'https://graph.microsoft.com/v1.0/directory/deletedItems/microsoft.graph.application?$filter=appId eq ''%s''' --query 'value[0].id' -o tsv 2>/dev/null || echo ''", appID)
		objIDBytes, err := testutils.RunCmd("bash", "-c", cmd)
		Expect(err).NotTo(HaveOccurred())
		objID := strings.TrimSpace(objIDBytes)
		if objID != "" {
			_, err := testutils.RunCmd("az", "rest", "--method", "DELETE", "--url", fmt.Sprintf("https://graph.microsoft.com/v1.0/directory/deletedItems/%s", objID))
			Expect(err).NotTo(HaveOccurred())
		}
	}

	// Delete Kubernetes namespaces
	for _, n := range res.Namespaces {
		_, err := testutils.RunCmd("kubectl", "--context", cl.KubeconfigPath, "delete", "ns", n, "--ignore-not-found", "--wait=true")
		Expect(err).NotTo(HaveOccurred())
		GinkgoWriter.Printf("Deleted namespace: %s\n", n)
	}

	// Cleanup azwi-created resources (if any)
	issuer := cl.IssuerURL
	if issuer != "" && issuer[len(issuer)-1] != '/' {
		issuer = issuer + "/"
	}
	for appName := range res.Apps {
		if strings.Contains(appName, "wi-test-sa") {
			_, err := testutils.RunCmd(
				"azwi", "serviceaccount", "delete",
				"--service-account-name", sa,
				"--service-account-namespace", ns,
				"--service-account-issuer-url", issuer,
				"--subscription-id", cl.AzureSubscriptionID,
				"--aad-application-name", appName,
				"--skip-phases", "role-assignment",
			)
			Expect(err).NotTo(HaveOccurred())
		}
	}

	if cl != nil {
		_ = cl.Teardown()
	}
	GinkgoWriter.Printf("✓ Azure resource cleanup completed\n")
}

var _ = AfterSuite(func() {
	if fallback.cluster != nil || fallback.resources != nil {
		By("Running global cleanup fallback")
		cleanup(fallback.cluster, fallback.resources)
	}
})

var _ = Describe("Azure Client Service Account Integration Tests", Ordered, func() {
	It("should create WI service account and authenticate to Azure", func() {
		appName := "wi-test-sa-app"
		// Create namespace for WI test
		_, err := testutils.RunCmd(
			"kubectl", "--context", cluster.KubeconfigPath, "create", "namespace", ns,
		)
		Expect(err).NotTo(HaveOccurred())
		resources.Namespaces = append(resources.Namespaces, ns)

		_, err = testutils.RunCmd(
			"kubectl", "config", "use-context", cluster.KubeconfigPath,
		)
		Expect(err).NotTo(HaveOccurred())

		issuer := cluster.IssuerURL
		if issuer != "" && issuer[len(issuer)-1] != '/' {
			issuer = issuer + "/"
		}

		_, err = testutils.RunCmd(
			"azwi", "serviceaccount", "create",
			"--service-account-name", sa,
			"--service-account-namespace", ns,
			"--service-account-issuer-url", issuer,
			"--subscription-id", cluster.AzureSubscriptionID,
			"--aad-application-name", appName,
			"--service-principal-name", appName,
			"--azure-role", "Reader",
			"--azure-scope", fmt.Sprintf("/subscriptions/%s", cluster.AzureSubscriptionID),
		)
		Expect(err).NotTo(HaveOccurred())

		// Track created app and SP
		appIDOut, err := testutils.RunCmd("az", "ad", "app", "list", "--display-name", appName, "--query", "[0].appId", "-o", "tsv")
		Expect(err).NotTo(HaveOccurred(), "Failed to lookup AAD app ID")
		appID := strings.TrimSpace(appIDOut)
		if appID != "" {
			resources.Apps[appName] = appID
			spObjectIDOut, spErr := testutils.RunCmd("az", "ad", "sp", "list", "--filter", fmt.Sprintf("appId eq '%s'", appID), "--query", "[0].id", "-o", "tsv")
			Expect(spErr).NotTo(HaveOccurred(), "Failed to lookup SP object ID")
			spObjectID := strings.TrimSpace(spObjectIDOut)
			if spObjectID != "" {
				resources.SPs[appID] = spObjectID
				resources.RoleAssignments = append(resources.RoleAssignments, roleAssignment{
					SPObjectID: spObjectID,
					Scope:      fmt.Sprintf("/subscriptions/%s", cluster.AzureSubscriptionID),
				})
			}
		}

		By("Building Azure client from SA token")
		ctx := context.Background()
		cred := v1alpha1.AzureCredential{
			ServiceAccountCredential: &v1alpha1.ServiceAccountCredential{ServiceAccountName: sa},
		}
		azClient, err := NewAzureClient(ctx, cluster.GetClient(), cred, cluster.AzureSubscriptionID, cluster.AzureTenantID, ns)
		Expect(err).NotTo(HaveOccurred(), "NewAzureClient failed")

		By("Validating Azure auth by listing MSIs")
		Eventually(func() error {
			_, e := azClient.MSI.NewListBySubscriptionPager(nil).NextPage(ctx)
			return e
		}, "2m", "10s").ShouldNot(HaveOccurred(), "Azure auth via SA token failed")
	})

	It("should authenticate to Azure using secret credential with client secret", func() {
		secretNs := "secret-auth-test"
		secretName := "azure-credentials"
		appName := "wi-secret-test-app"

		createNs := func(ns string) {
			_, err := testutils.RunCmd("kubectl", "--context", cluster.KubeconfigPath, "create", "namespace", ns)
			Expect(err).NotTo(HaveOccurred())
			resources.Namespaces = append(resources.Namespaces, ns)
		}
		getAppID := func(name string) string {
			out, err := testutils.RunCmd(
				"az", "ad", "app", "list", "--display-name", name, "--query", "[0].appId", "-o", "tsv",
			)
			Expect(err).NotTo(HaveOccurred())
			return strings.TrimSpace(out)
		}
		getSPID := func(appID string) string {
			out, err := testutils.RunCmd(
				"az", "ad", "sp", "list", "--filter", fmt.Sprintf("appId eq '%s'", appID), "--query", "[0].id", "-o", "tsv",
			)
			Expect(err).NotTo(HaveOccurred())
			return strings.TrimSpace(out)
		}

		createNs(secretNs)

		// Create app registration
		appOut, err := testutils.RunCmd("az", "ad", "app", "create", "--display-name", appName, "-o", "json")
		Expect(err).NotTo(HaveOccurred(), "Failed to create AAD app: %s", appOut)
		appID := getAppID(appName)
		Expect(appID).NotTo(BeEmpty())
		resources.Apps[appName] = appID

		// Create service principal
		spOut, err := testutils.RunCmd("az", "ad", "sp", "create", "--id", appID, "-o", "json")
		Expect(err).NotTo(HaveOccurred(), "Failed to create SP: %s", spOut)
		spObjectID := getSPID(appID)
		Expect(spObjectID).NotTo(BeEmpty())
		resources.SPs[appID] = spObjectID

		// Create client secret
		secretOut, err := testutils.RunCmd("az", "ad", "app", "credential", "reset", "--id", appID, "-o", "json")
		Expect(err).NotTo(HaveOccurred(), "failed to create client secret: %s", secretOut)
		var jsonLines []string
		for _, l := range strings.Split(secretOut, "\n") {
			if !strings.HasPrefix(l, "WARNING:") && strings.TrimSpace(l) != "" {
				jsonLines = append(jsonLines, l)
			}
		}
		var credData struct{ Password string }
		Expect(json.Unmarshal([]byte(strings.Join(jsonLines, "\n")), &credData)).NotTo(HaveOccurred())
		clientSecret := credData.Password
		Expect(clientSecret).NotTo(BeEmpty())

		// Assign Reader role at subscription level
		roleScope := fmt.Sprintf("/subscriptions/%s", cluster.AzureSubscriptionID)
		_, err = testutils.RunCmd(
			"az", "role", "assignment", "create",
			"--assignee", spObjectID, "--role", "Reader", "--scope", roleScope,
		)
		Expect(err).NotTo(HaveOccurred())
		resources.RoleAssignments = append(resources.RoleAssignments, roleAssignment{
			SPObjectID: spObjectID, Scope: roleScope,
		})
		// Give it time to propagate
		time.Sleep(10 * time.Second)

		// Wait for propagation before OAuth2 test
		time.Sleep(12 * time.Second)

		// Quick direct OAuth2 flow/validation
		form := url.Values{
			"grant_type":    {"client_credentials"},
			"client_id":     {appID},
			"client_secret": {clientSecret},
			"scope":         {"https://management.azure.com/.default"},
		}
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost,
			fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", cluster.AzureTenantID),
			strings.NewReader(form.Encode()),
		)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			Fail(fmt.Sprintf("Token request failed: %v", err))
		}
		defer resp.Body.Close()
		Expect(resp.StatusCode).To(Equal(http.StatusOK),
			"Client secret should yield access token, got HTTP %d", resp.StatusCode)

		// Store in Kubernetes Secret for operator validation
		k8sSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: secretNs},
			Data: map[string][]byte{
				"client-id":     []byte(appID),
				"client-secret": []byte(clientSecret),
			},
		}
		Expect(cluster.GetClient().Create(context.Background(), k8sSecret)).NotTo(HaveOccurred())

		ctx := context.Background()
		cred := v1alpha1.AzureCredential{
			SecretCredential: &v1alpha1.SecretCredential{SecretName: secretName},
		}
		azClient, err := NewAzureClient(ctx, cluster.GetClient(), cred, cluster.AzureSubscriptionID, cluster.AzureTenantID, secretNs)
		Expect(err).NotTo(HaveOccurred())
		_, err = azClient.MSI.NewListBySubscriptionPager(nil).NextPage(ctx)
		Expect(err).NotTo(HaveOccurred())
	})
})
