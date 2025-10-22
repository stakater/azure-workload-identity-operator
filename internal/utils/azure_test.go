package utils

import (
	"testing"
)

func TestCreationPolicy(t *testing.T) {
	tests := []struct {
		name     string
		policy   CreationPolicy
		expected string
	}{
		{"replace policy", CreationPolicyReplace, "replace"},
		{"override policy", CreationPolicyOverride, "override"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if string(tt.policy) != tt.expected {
				t.Errorf("got %v, want %v", tt.policy, tt.expected)
			}
		})
	}
}

func TestStorageConfig(t *testing.T) {
	config := StorageConfig{
		StorageAccountName: "testaccount",
		ResourceGroup:      "testrg",
		Location:           "swedencentral",
		BlobContainerName:  "$web",
		CreationPolicy:     CreationPolicyReplace,
	}

	if config.StorageAccountName != "testaccount" {
		t.Errorf("got %v, want testaccount", config.StorageAccountName)
	}
	if config.Location != "swedencentral" {
		t.Errorf("got %v, want swedencentral", config.Location)
	}
	if config.CreationPolicy != CreationPolicyReplace {
		t.Errorf("got %v, want replace", config.CreationPolicy)
	}
}

func TestGetIssuerURL(t *testing.T) {
	client := &AzureClient{}

	tests := []struct {
		name          string
		storageAcct   string
		containerName string
		expected      string
	}{
		{
			name:          "standard container",
			storageAcct:   "myaccount",
			containerName: "mycontainer",
			expected:      "https://myaccount.blob.core.windows.net/mycontainer",
		},
		{
			name:          "$web container",
			storageAcct:   "oidcissuer",
			containerName: "$web",
			expected:      "https://oidcissuer.blob.core.windows.net/$web",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := client.GetIssuerURL(tt.storageAcct, tt.containerName)
			if result != tt.expected {
				t.Errorf("got %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestNewAzureClient_ValidationErrors(t *testing.T) {
	tests := []struct {
		name         string
		tenantID     string
		clientID     string
		clientSecret string
		subID        string
		shouldError  bool
	}{
		{
			name:         "all empty",
			tenantID:     "",
			clientID:     "",
			clientSecret: "",
			subID:        "",
			shouldError:  true,
		},
		{
			name:         "missing tenant",
			tenantID:     "",
			clientID:     "client-id",
			clientSecret: "secret",
			subID:        "sub-id",
			shouldError:  true,
		},
		{
			name:         "missing client secret",
			tenantID:     "tenant-id",
			clientID:     "client-id",
			clientSecret: "",
			subID:        "sub-id",
			shouldError:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewAzureClient(tt.tenantID, tt.clientID, tt.clientSecret, tt.subID)
			if tt.shouldError && err == nil {
				t.Error("expected error, got nil")
			}
		})
	}
}
