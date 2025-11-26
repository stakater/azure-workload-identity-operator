/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package utils

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	. "github.com/onsi/ginkgo/v2" // nolint:revive,staticcheck
)

// AzureTestSetup contains the credentials, client, and cleanup function
type AzureTestSetup struct {
	Credentials *AzureCredentials
	Client      interface{} // Will be cast to the actual AzureClient type in tests
	Cleanup     func()
}

// SetupAzureCredentials creates Azure credentials using the setup script
func SetupAzureCredentials(suffix string) (*AzureTestSetup, error) {
	// Get the project root directory
	projectRoot, err := GetProjectRoot()
	if err != nil {
		return nil, fmt.Errorf("failed to get project root: %w", err)
	}

	// Path to the setup script
	setupScript := filepath.Join(projectRoot, "scripts", "setup-azure-env.sh")

	// Create unique environment file name
	envFileName := fmt.Sprintf(".env.%s", suffix)
	envFile := filepath.Join(projectRoot, envFileName)

	// Check if setup script exists
	if _, err := os.Stat(setupScript); os.IsNotExist(err) {
		return nil, fmt.Errorf("setup script not found at %s", setupScript)
	}

	// Run the setup script with the environment file as an argument
	cmd := exec.Command("bash", setupScript, envFile)
	cmd.Dir = projectRoot

	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("failed to run setup script: %v, output: %s", err, string(output))
	}

	GinkgoWriter.Printf("Setup script output: %s\n", string(output))

	// Load Azure credentials from the environment file
	creds, err := LoadAzureCredentials(envFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load Azure credentials: %w", err)
	}

	// Validate credentials using Azure native client with retry
	retryConfig := RetryConfig{
		MaxRetries: 10,
		Delay:      2 * time.Second,
		Operation:  "Azure Credential Validation",
	}

	ctx := context.Background()
	err = RetryWithBackoff(ctx, retryConfig, func() error {
		return validateAzureCredentials(creds)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to validate Azure credentials after retries: %w", err)
	}

	// Create cleanup function
	cleanup := func() {
		// Run teardown script if available
		teardownScript := filepath.Join(projectRoot, "scripts", "teardown-env.sh")
		if _, err := os.Stat(teardownScript); err == nil {
			cmd := exec.Command("bash", teardownScript, envFile)
			cmd.Dir = projectRoot
			output, err := cmd.CombinedOutput()
			if err != nil {
				GinkgoWriter.Printf("Failed to run teardown script: %v, output: %s\n", err, string(output))
			} else {
				GinkgoWriter.Printf("Teardown script output: %s\n", string(output))
			}
		} else {
			// Fallback: just remove the environment file
			if err := os.Remove(envFile); err != nil {
				GinkgoWriter.Printf("Failed to remove environment file: %v\n", err)
			}
		}
		GinkgoWriter.Printf("Azure client cleanup completed\n")
	}

	// Return the setup struct with credentials and cleanup function
	return &AzureTestSetup{
		Credentials: creds,
		Client:      nil, // Client will be created in the test files
		Cleanup:     cleanup,
	}, nil
}

// validateAzureCredentials validates Azure credentials using the native Azure SDK
func validateAzureCredentials(creds *AzureCredentials) error {
	ctx := context.Background()

	// Create Azure credential using client secret
	cred, err := azidentity.NewClientSecretCredential(
		creds.TenantID,
		creds.ClientID,
		creds.ClientSecret,
		nil,
	)
	if err != nil {
		return fmt.Errorf("failed to create Azure credential: %w", err)
	}

	// Create resource groups client to test authentication
	client, err := armresources.NewResourceGroupsClient(creds.SubscriptionID, cred, nil)
	if err != nil {
		return fmt.Errorf("failed to create resource groups client: %w", err)
	}

	// Test authentication by listing resource groups (this requires valid credentials)
	pager := client.NewListPager(nil)
	_, err = pager.NextPage(ctx)
	if err != nil {
		return fmt.Errorf("authentication test failed: %w", err)
	}

	GinkgoWriter.Printf("✓ Azure credentials validated successfully\n")
	return nil
}

// RetryConfig holds configuration for retry operations
type RetryConfig struct {
	MaxRetries int
	Delay      time.Duration
	Operation  string
}

// RetryWithBackoff executes a function with retry logic and exponential backoff
func RetryWithBackoff(ctx context.Context, config RetryConfig, operation func() error) error {
	var lastErr error

	for i := 0; i < config.MaxRetries; i++ {
		GinkgoWriter.Printf("  %s attempt %d/%d\n", config.Operation, i+1, config.MaxRetries)

		err := operation()
		if err == nil {
			GinkgoWriter.Printf("  ✓ %s succeeded\n", config.Operation)
			return nil
		}

		lastErr = err
		GinkgoWriter.Printf("  %s failed: %v\n", config.Operation, err)

		if i < config.MaxRetries-1 {
			GinkgoWriter.Printf("  Retrying in %v...\n", config.Delay)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(config.Delay):
				// Continue to next iteration
			}
		}
	}

	return fmt.Errorf("%s failed after %d attempts: %w", config.Operation, config.MaxRetries, lastErr)
}

// parseEnvFile parses a .env file and returns a map of key-value pairs
func parseEnvFile(envFile string) (map[string]string, error) {
	content, err := os.ReadFile(envFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read env file: %w", err)
	}

	envVars := make(map[string]string)
	lines := strings.Split(string(content), "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])

		// Remove quotes if present
		hasQuotes := len(value) >= 2 &&
			((value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\''))
		if hasQuotes {
			value = value[1 : len(value)-1]
		}

		envVars[key] = value
	}

	return envVars, nil
}

// AzureCredentials holds Azure authentication credentials
type AzureCredentials struct {
	TenantID       string
	ClientID       string
	ClientSecret   string
	SubscriptionID string
	ResourceGroup  string
	Location       string
	Container      string
}

// LoadAzureCredentials loads all Azure credentials from a .env file
func LoadAzureCredentials(envFile string) (*AzureCredentials, error) {
	envVars, err := parseEnvFile(envFile)
	if err != nil {
		return nil, err
	}

	// Validate required credentials
	requiredFields := []string{"AZ_TENANT_ID", "AZ_CLIENT_ID", "AZ_CLIENT_SECRET", "AZ_SUBSCRIPTION_ID"}
	for _, field := range requiredFields {
		if envVars[field] == "" {
			return nil, fmt.Errorf("%s is required", field)
		}
	}

	return &AzureCredentials{
		TenantID:       envVars["AZ_TENANT_ID"],
		ClientID:       envVars["AZ_CLIENT_ID"],
		ClientSecret:   envVars["AZ_CLIENT_SECRET"],
		SubscriptionID: envVars["AZ_SUBSCRIPTION_ID"],
		ResourceGroup:  envVars["AZ_RESOURCE_GROUP"],
		Location:       envVars["AZ_LOCATION"],
		Container:      envVars["AZ_CONTAINER"],
	}, nil
}
