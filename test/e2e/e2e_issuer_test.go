package e2e

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/stakater/workload-identity-operator/test/utils"
)

const (
	issuerNamespace      = "workload-identity"
	issuerName           = "example-issuer"
	saSecretNamespace    = "openshift-kubeapi-server"
	credentialSecretName = "issuer-config"
	signingKeySecretName = "issuer-signing-key"
)

var _ = Describe("Issuer E2E", Ordered, func() {
	BeforeAll(func() {
		By("reading environment variables")
		envFile := ".env.e2e_issuer"
		env, err := utils.ReadEnvFile(envFile)
		Expect(err).NotTo(HaveOccurred(), "failed to read environment variables")
		tenantId := env["AZ_TENANT_ID"]
		subscriptionId := env["AZ_SUBSCRIPTION_ID"]
		clientId := env["AZ_CLIENT_ID"]
		clientSecret := env["AZ_CLIENT_SECRET"]

		By("creating issuer namespace")
		_, err = utils.RunCmd("kubectl", "create", "ns", issuerNamespace)
		if err != nil {
			By(fmt.Sprintf("namespace %s may already exist: %v", issuerNamespace, err))
		}

		By("creating credential secret")
		_, err = utils.DeployTemplateFile("test/resources/azure_credential_secrets.yaml", map[string]string{
			"name":           credentialSecretName,
			"namespace":      issuerNamespace,
			"tenantId":       tenantId,
			"subscriptionId": subscriptionId,
			"clientId":       clientId,
			"clientSecret":   clientSecret,
		})
		Expect(err).NotTo(HaveOccurred(), "failed to deploy azure credential secrets")

		By("creating signing key secret")
		// Generate a valid RSA private key using openssl
		privateKeyPEM, err := utils.RunCmd("openssl", "genrsa", "2048")
		Expect(err).NotTo(HaveOccurred(), "failed to generate RSA private key with openssl")
		// Derive public key using a temp file
		tmpDir := os.TempDir()
		privPath := filepath.Join(tmpDir, "wi-e2e-priv.pem")
		_ = os.WriteFile(privPath, []byte(privateKeyPEM), 0600)
		publicKeyPEM, err := utils.RunCmd("openssl", "rsa", "-in", privPath, "-pubout")
		Expect(err).NotTo(HaveOccurred(), "failed to derive RSA public key with openssl")

		// Encode for Secret.data
		b64Priv := base64.StdEncoding.EncodeToString([]byte(privateKeyPEM))
		b64Pub := base64.StdEncoding.EncodeToString([]byte(publicKeyPEM))

		_, err = utils.DeployTemplateFile("test/resources/sa_signing_secret.yaml", map[string]string{
			"name":       signingKeySecretName,
			"namespace":  issuerNamespace,
			"privateKey": b64Priv,
			"publicKey":  b64Pub,
		})
		Expect(err).NotTo(HaveOccurred(), "failed to deploy sa signing secret")
	})

	AfterAll(func() {
		By("cleaning up Issuer")
		_, _ = utils.RunCmd("kubectl", "delete", "issuer", issuerName, "-n", issuerNamespace, "--ignore-not-found=true")

		By("cleaning up secrets")
		_, _ = utils.RunCmd("kubectl", "delete", "secret", credentialSecretName, "-n", issuerNamespace, "--ignore-not-found=true")
		_, _ = utils.RunCmd("kubectl", "delete", "secret", signingKeySecretName, "-n", issuerNamespace, "--ignore-not-found=true")

		By("cleaning up namespace")
		_, _ = utils.RunCmd("kubectl", "delete", "ns", issuerNamespace, "--ignore-not-found=true")
	})

	It("should create required secrets", func() {
		By("verifying Azure credential secret exists")
		_, err := utils.RunCmd("kubectl", "get", "secret", credentialSecretName, "-n", issuerNamespace)
		Expect(err).NotTo(HaveOccurred(), "Azure credential secret '%s' not found in namespace '%s'", credentialSecretName, issuerNamespace)

		By("verifying signing key secret exists")
		_, err = utils.RunCmd("kubectl", "get", "secret", signingKeySecretName, "-n", issuerNamespace)
		Expect(err).NotTo(HaveOccurred(), "Signing key secret '%s' not found in namespace '%s'", signingKeySecretName, issuerNamespace)
	})
})
