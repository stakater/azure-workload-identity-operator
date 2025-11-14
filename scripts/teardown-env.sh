#!/bin/bash
set -e

ENV_FILE="${1:-.env.test}"
[ -f "$ENV_FILE" ] || { echo "Error: $ENV_FILE not found"; exit 1; }
source "$ENV_FILE"

# Delete kind cluster (if any)
[ -n "$CLUSTER_NAME" ] && kind get clusters | grep -q "$CLUSTER_NAME" && \
  { kind delete cluster --name "$CLUSTER_NAME"; }

# Delete resource groups tagged by cluster name, or fallback to explicit group
if [ -n "$CLUSTER_NAME" ]; then
  for rg in $(az group list --query "[?tags.ClusterName=='$CLUSTER_NAME'].name" -o tsv); do
    [ -n "$rg" ] && az group delete -n "$rg" --yes --no-wait 2>/dev/null || true
  done
elif [ -n "$AZ_RESOURCE_GROUP" ]; then
  az group exists -n "$AZ_RESOURCE_GROUP" | grep -q true && \
    az group delete -n "$AZ_RESOURCE_GROUP" --yes --no-wait
fi

# Delete service principal
[ -n "$AZ_CLIENT_ID" ] && az ad sp show --id "$AZ_CLIENT_ID" &>/dev/null && \
  az ad sp delete --id "$AZ_CLIENT_ID" 2>/dev/null || true

# Cleanup local files
rm -f "$ENV_FILE"
[ -n "$CLUSTER_NAME" ] && rm -f "${CLUSTER_NAME}-"*.{pub,key,yaml}

echo "✓ Teardown complete"
