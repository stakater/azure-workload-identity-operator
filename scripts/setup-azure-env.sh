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

# Fixed service principal name
SP_NAME="workload-identity-operator-e2e"
EXISTING_SP=$(az ad sp list --display-name "$SP_NAME" --query "[0].appId" -o tsv 2>/dev/null || echo "")

if [ -n "$EXISTING_SP" ]; then
    echo "Resetting credentials for SP: $SP_NAME"
    AZ_CLIENT_ID=$EXISTING_SP
    AZ_CLIENT_SECRET=$(az ad sp credential reset --id $EXISTING_SP --query password -o tsv)
else
    echo "Creating service principal: $SP_NAME"
    SP_OUTPUT=$(az ad sp create-for-rbac --name "$SP_NAME" --role Contributor \
      --scopes /subscriptions/$AZ_SUBSCRIPTION_ID --output json)
    AZ_CLIENT_ID=$(echo $SP_OUTPUT | jq -r '.appId')
    AZ_CLIENT_SECRET=$(echo $SP_OUTPUT | jq -r '.password')
fi

# Wait for credentials to be usable (retry with exponential backoff)
echo "Validating credentials..."
MAX_RETRIES=10
RETRY=0
while [ $RETRY -lt $MAX_RETRIES ]; do
    if az login --service-principal -u $AZ_CLIENT_ID -p $AZ_CLIENT_SECRET --tenant $AZ_TENANT_ID >/dev/null 2>&1; then
        echo "✓ Credentials validated"
        break
    fi
    RETRY=$((RETRY + 1))
    WAIT_TIME=$((2 ** RETRY))
    [ $RETRY -lt $MAX_RETRIES ] && echo "  Retry $RETRY/$MAX_RETRIES in ${WAIT_TIME}s..." && sleep $WAIT_TIME
done

if [ $RETRY -eq $MAX_RETRIES ]; then
    echo "Error: Credentials failed validation after $MAX_RETRIES attempts"
    exit 1
fi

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
echo ""
echo "Run tests: source $ENV_FILE && go test ./internal/utils -run TestAzureE2E -v \\"
echo "  -az-tenant-id \$AZ_TENANT_ID -az-client-id \$AZ_CLIENT_ID -az-client-secret \$AZ_CLIENT_SECRET \\"
echo "  -az-subscription-id \$AZ_SUBSCRIPTION_ID -az-resource-group \$AZ_RESOURCE_GROUP -az-location \$AZ_LOCATION"
