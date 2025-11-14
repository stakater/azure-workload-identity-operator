#!/bin/bash
set -e

# Handle arguments: if only one arg provided, treat it as cluster name
# Otherwise: $1 = env file path, $2 = cluster name
if [ $# -eq 1 ]; then
    CLUSTER_NAME="$1"
    ENV_FILE=".env.$1"
else
    ENV_FILE="${1:-.env.issuer}"
    CLUSTER_NAME="${2:-}"
fi

# Check prerequisites
command -v az >/dev/null 2>&1 || { echo "Error: Azure CLI not installed"; exit 1; }
command -v openssl >/dev/null 2>&1 || { echo "Error: OpenSSL not installed"; exit 1; }
command -v kind >/dev/null 2>&1 || { echo "Error: kind not installed"; exit 1; }
command -v kubectl >/dev/null 2>&1 || { echo "Error: kubectl not installed"; exit 1; }
command -v docker >/dev/null 2>&1 || { echo "Error: docker not installed"; exit 1; }

# Check if Docker is running
if ! docker info >/dev/null 2>&1; then
    echo "Error: Docker daemon is not running"
    echo "Please start Docker Desktop or Docker daemon"
    echo "On macOS: open /Applications/Docker.app"
    exit 1
fi

az account show >/dev/null 2>&1 || { echo "Error: Not logged in. Run: az login"; exit 1; }

# Get Azure info
AZ_SUBSCRIPTION_ID=$(az account show --query id -o tsv)
AZ_TENANT_ID=$(az account show --query tenantId -o tsv)

# Use stable filenames scoped by cluster name (no timestamps)


# Generate resource names
RESOURCE_GROUP="${CLUSTER_NAME}"
STORAGE_ACCOUNT="workloadidtest"  
LOCATION="swedencentral"
CONTAINER_NAME="\$web"

echo "Setting up OIDC Issuer test environment for: $CLUSTER_NAME"

# Create resources with tags
az group create --name "$RESOURCE_GROUP" --location "$LOCATION" \
  --tags ClusterName="$CLUSTER_NAME" \
  --output none

# Create storage account (may already exist from another cluster, that's ok)
az storage account create --name "$STORAGE_ACCOUNT" --resource-group "$RESOURCE_GROUP" \
  --location "$LOCATION" --sku Standard_LRS --kind StorageV2 --https-only true \
  --allow-blob-public-access true \
  --tags ClusterName="$CLUSTER_NAME" \
  --output none

STORAGE_KEY=$(az storage account keys list --resource-group "$RESOURCE_GROUP" \
  --account-name "$STORAGE_ACCOUNT" --query '[0].value' -o tsv)

az storage container create --name "$CONTAINER_NAME" --account-name "$STORAGE_ACCOUNT" \
  --account-key "$STORAGE_KEY" --public-access blob \
  --metadata ClusterName="$CLUSTER_NAME" \
  --output none

# Generate single keypair for both JWKS and kube-apiserver
PRIVATE_KEY_FILE="/tmp/${CLUSTER_NAME}-issuer-key.pem"
openssl genrsa -out "$PRIVATE_KEY_FILE" 2048
ISSUER_URL="https://$STORAGE_ACCOUNT.blob.core.windows.net/$CONTAINER_NAME/"

# Derive JWKS from the same key using azwi (per docs)
PUB_KEY_FILE="/tmp/${CLUSTER_NAME}-issuer-key.pub"
openssl rsa -in "$PRIVATE_KEY_FILE" -pubout -out "$PUB_KEY_FILE" >/dev/null 2>&1
JWKS_FILE="/tmp/${CLUSTER_NAME}-jwks.json"
azwi jwks --public-keys "$PUB_KEY_FILE" --output-file "$JWKS_FILE"

az storage blob upload --account-name "$STORAGE_ACCOUNT" --account-key "$STORAGE_KEY" \
  --container-name "$CONTAINER_NAME" --file "$JWKS_FILE" \
  --name "openid/v1/jwks" \
  --content-type "application/json" \
  --metadata ClusterName="$CLUSTER_NAME" \
  --overwrite \
  --output none

echo "{\"issuer\":\"$ISSUER_URL\",\"jwks_uri\":\"${ISSUER_URL}openid/v1/jwks\",\"response_types_supported\":[\"id_token\"],\"subject_types_supported\":[\"public\"],\"id_token_signing_alg_values_supported\":[\"RS256\"]}" | \
az storage blob upload --account-name "$STORAGE_ACCOUNT" --account-key "$STORAGE_KEY" \
  --container-name "$CONTAINER_NAME" --name ".well-known/openid-configuration" \
  --file /dev/stdin --content-type "application/json" \
  --metadata ClusterName="$CLUSTER_NAME" \
  --overwrite \
  --output none

echo "✓ Azure resources ready (Issuer URL: $ISSUER_URL)"
echo "Creating kind cluster..."

# Delete existing cluster if it exists
if kind get clusters | grep -q "^${CLUSTER_NAME}$"; then
    echo "Deleting existing kind cluster: $CLUSTER_NAME"
    kind delete cluster --name "$CLUSTER_NAME" 2>/dev/null || true
fi

# Use the SAME private key for the cluster as used for publishing JWKS
openssl rsa -in "$PRIVATE_KEY_FILE" -pubout -out "/tmp/${CLUSTER_NAME}-issuer-key.pub"

# Create kind cluster configuration
KIND_CONFIG_FILE="${CLUSTER_NAME}-kind-config.yaml"
cat > "$KIND_CONFIG_FILE" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: $CLUSTER_NAME
nodes:
- role: control-plane
  extraMounts:
    - hostPath: /tmp/${CLUSTER_NAME}-issuer-key.pub
      containerPath: /etc/kubernetes/pki/sa.pub
    - hostPath: $PRIVATE_KEY_FILE
      containerPath: /etc/kubernetes/pki/sa.key
  kubeadmConfigPatches:
  - |
    kind: ClusterConfiguration
    apiServer:
      extraArgs:
        service-account-issuer: $ISSUER_URL
        service-account-key-file: /etc/kubernetes/pki/sa.pub
        service-account-signing-key-file: /etc/kubernetes/pki/sa.key
    controllerManager:
      extraArgs:
        service-account-private-key-file: /etc/kubernetes/pki/sa.key
EOF

# Create kind cluster
kind create cluster --name "$CLUSTER_NAME" --config "$KIND_CONFIG_FILE"

rm -f "$PUB_KEY_FILE" "$JWKS_FILE" "$KIND_CONFIG_FILE" "$PRIVATE_KEY_FILE"
echo "✓ Kind cluster ready: $CLUSTER_NAME"

# Write environment file
cat > "$ENV_FILE" << EOF
AZ_SUBSCRIPTION_ID=$AZ_SUBSCRIPTION_ID
AZ_TENANT_ID=$AZ_TENANT_ID
AZ_RESOURCE_GROUP=$RESOURCE_GROUP
AZ_STORAGE_ACCOUNT=$STORAGE_ACCOUNT
AZ_STORAGE_KEY=$STORAGE_KEY
AZ_LOCATION=$LOCATION
AZ_CONTAINER=$CONTAINER_NAME
ISSUER_URL=$ISSUER_URL
CLUSTER_NAME=$CLUSTER_NAME
KUBECONFIG_CONTEXT=kind-$CLUSTER_NAME
EOF


echo "✓ Setup complete"
echo "  Cluster: $CLUSTER_NAME"
echo "  Issuer: $ISSUER_URL"
echo "  Context: kind-$CLUSTER_NAME"
