#!/bin/bash
set -e

ENV_FILE="${1}"
[ -n "$ENV_FILE" ] || { echo "Usage: $0 <output-env-file>"; echo "Example: $0 .env.test"; exit 1; }

# Check prerequisites
command -v az >/dev/null 2>&1 || { echo "Error: Azure CLI not installed"; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "Error: jq not installed"; exit 1; }
az account show >/dev/null 2>&1 || { echo "Error: Not logged in. Run: az login"; exit 1; }

# Get Azure info
AZ_SUBSCRIPTION_ID=$(az account show --query id -o tsv)
AZ_TENANT_ID=$(az account show --query tenantId -o tsv)

# Generate unique service principal name with timestamp
SP_NAME="workload-identity-operator-e2e-$(date +%s)"
echo "Creating service principal: $SP_NAME"
# Create service principal without role first (create-for-rbac doesn't support User Access Administrator)
SP_OUTPUT=$(az ad sp create-for-rbac --name "$SP_NAME" --skip-assignment --output json)
AZ_CLIENT_ID=$(echo $SP_OUTPUT | jq -r '.appId')
AZ_CLIENT_SECRET=$(echo $SP_OUTPUT | jq -r '.password')

# Grant Contributor role to allow creating Azure resources (User Assigned Managed Identities, etc.)
echo "Granting Contributor role to service principal..."
az role assignment create --assignee "$AZ_CLIENT_ID" --role "Contributor" \
  --scope /subscriptions/$AZ_SUBSCRIPTION_ID --output none 2>&1 || {
  echo "Warning: Failed to assign Contributor role. The service principal needs this role to create Azure resources."
}

# Grant User Access Administrator role to allow assigning roles to other workload identities
echo "Granting User Access Administrator role to service principal..."
az role assignment create --assignee "$AZ_CLIENT_ID" --role "User Access Administrator" \
  --scope /subscriptions/$AZ_SUBSCRIPTION_ID --output none 2>&1 || {
  echo "Warning: Failed to assign User Access Administrator role. The service principal may need this role to assign permissions to workload identities."
}

# Write environment file
cat > "$ENV_FILE" << EOF
AZ_TENANT_ID=$AZ_TENANT_ID
AZ_CLIENT_ID=$AZ_CLIENT_ID
AZ_CLIENT_SECRET=$AZ_CLIENT_SECRET
AZ_SUBSCRIPTION_ID=$AZ_SUBSCRIPTION_ID
AZ_RESOURCE_GROUP=oidc-issuer-test-rg
AZ_LOCATION=swedencentral
AZ_CONTAINER=\$web
EOF

echo "✓ Created $ENV_FILE"
echo "  Tenant: $AZ_TENANT_ID"
echo "  Client: $AZ_CLIENT_ID"
echo "Credentials created successfully"