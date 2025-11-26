package utils

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// LocalClusterSetup contains the cluster configuration
type LocalClusterSetup struct {
	ClusterName         string
	KubeconfigPath      string
	Client              client.Client
	AzureTenantID       string
	AzureSubscriptionID string
	IssuerURL           string
	EnvFile             string
}

// SetupLocalCluster creates a local Kubernetes cluster by calling the setup script
func SetupLocalCluster(clusterName string) (*LocalClusterSetup, error) {
	ginkgo.By("Setting up local cluster with Azure issuer environment")

	// Find project root
	projectRoot, err := findProjectRoot()
	if err != nil {
		return nil, fmt.Errorf("failed to locate project root: %w", err)
	}

	// Run the setup script
	scriptPath := filepath.Join(projectRoot, "scripts", "setup-issuer-env.sh")
	ginkgo.By(fmt.Sprintf("Running setup script: %s with cluster: %s", scriptPath, clusterName))

	cmd := exec.Command("bash", scriptPath, clusterName)
	cmd.Dir = projectRoot
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err = cmd.Run()
	if err != nil {
		return nil, fmt.Errorf("setup script failed: %w", err)
	}

	// Load environment variables
	envFile := filepath.Join(projectRoot, fmt.Sprintf(".env.%s", clusterName))
	envVars, err := loadEnvFile(envFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load env file: %w", err)
	}

	// Create Kubernetes client
	kubeconfigContext := envVars["KUBECONFIG_CONTEXT"]
	if kubeconfigContext == "" {
		kubeconfigContext = fmt.Sprintf("kind-%s", envVars["CLUSTER_NAME"])
	}

	config := clientcmd.NewDefaultClientConfigLoadingRules()
	restConfig, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load kubeconfig: %w", err)
	}

	overrides := &clientcmd.ConfigOverrides{CurrentContext: kubeconfigContext}
	clientConfig := clientcmd.NewDefaultClientConfig(*restConfig, overrides)
	cfg, err := clientConfig.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to get client config: %w", err)
	}

	controllerClient, err := client.New(cfg, client.Options{})
	if err != nil {
		return nil, fmt.Errorf("failed to create controller client: %w", err)
	}

	return &LocalClusterSetup{
		ClusterName:         envVars["CLUSTER_NAME"],
		KubeconfigPath:      kubeconfigContext,
		Client:              controllerClient,
		AzureTenantID:       envVars["AZ_TENANT_ID"],
		AzureSubscriptionID: envVars["AZ_SUBSCRIPTION_ID"],
		IssuerURL:           envVars["ISSUER_URL"],
		EnvFile:             envFile,
	}, nil
}

// GetClient returns the controller-runtime client
func (l *LocalClusterSetup) GetClient() client.Client {
	return l.Client
}

// Teardown calls the teardown script
func (l *LocalClusterSetup) Teardown() error {
	ginkgo.By("Tearing down cluster and Azure resources")

	if l.EnvFile == "" {
		return fmt.Errorf("env file path not set")
	}

	if _, err := os.Stat(l.EnvFile); os.IsNotExist(err) {
		ginkgo.By("Env file does not exist, skipping teardown")
		return nil
	}

	projectRoot, err := findProjectRoot()
	if err != nil {
		return fmt.Errorf("failed to locate project root: %w", err)
	}

	scriptPath := filepath.Join(projectRoot, "scripts", "teardown-env.sh")
	cmd := exec.Command("bash", scriptPath, l.EnvFile)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err = cmd.Run()
	if err != nil {
		return fmt.Errorf("teardown script failed: %w", err)
	}

	ginkgo.By("✓ Teardown complete")
	return nil
}

func loadEnvFile(envFile string) (map[string]string, error) {
	content, err := os.ReadFile(envFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read env file: %w", err)
	}

	envVars := make(map[string]string)
	lines := strings.Split(string(content), "\n")
	for _, line := range lines {
		if strings.Contains(line, "=") {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				envVars[parts[0]] = parts[1]
			}
		}
	}

	return envVars, nil
}

func findProjectRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("go.mod not found in any parent directory")
}
