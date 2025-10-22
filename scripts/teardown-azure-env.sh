#!/bin/bash
set -e

ENV_FILE="${1:-.env.test}"
[ -f "$ENV_FILE" ] || { echo "Error: $ENV_FILE not found. Usage: $0 <env-file>"; exit 1; }

source "$ENV_FILE"
[ -n "$AZ_CLIENT_ID" ] || { echo "Error: AZ_CLIENT_ID not set in $ENV_FILE"; exit 1; }

echo "Deleting resources from: $ENV_FILE"
echo "  Client ID: $AZ_CLIENT_ID"
echo "  Resource Group: ${AZ_RESOURCE_GROUP:-<none>}"
read -p "Continue? (yes/no): " CONFIRM
[ "$CONFIRM" = "yes" ] || { echo "Aborted"; exit 0; }

# Delete resource group (async)
if [ -n "$AZ_RESOURCE_GROUP" ] && az group exists -n "$AZ_RESOURCE_GROUP" | grep -q true; then
    echo "Deleting resource group: $AZ_RESOURCE_GROUP"
    az group delete -n "$AZ_RESOURCE_GROUP" --yes --no-wait
    echo "✓ Resource group deletion initiated (async)"
fi

# Delete service principal with retry
if az ad sp show --id "$AZ_CLIENT_ID" &>/dev/null; then
    echo "Deleting service principal..."
    MAX_RETRIES=5
    RETRY=0
    while [ $RETRY -lt $MAX_RETRIES ]; do
        if az ad sp delete --id "$AZ_CLIENT_ID" 2>/dev/null; then
            echo "✓ Service principal deleted"
            break
        fi
        RETRY=$((RETRY + 1))
        [ $RETRY -lt $MAX_RETRIES ] && echo "  Retry $RETRY/$MAX_RETRIES..." && sleep 2
    done
    
    if [ $RETRY -eq $MAX_RETRIES ]; then
        echo "Warning: Failed to delete service principal after $MAX_RETRIES attempts"
    fi
fi

# Wait for resource group deletion to complete (optional, verify it's gone)
if [ -n "$AZ_RESOURCE_GROUP" ]; then
    echo "Verifying resource group deletion..."
    MAX_WAIT=30
    WAITED=0
    while [ $WAITED -lt $MAX_WAIT ]; do
        if ! az group exists -n "$AZ_RESOURCE_GROUP" | grep -q true; then
            echo "✓ Resource group deleted"
            break
        fi
        WAITED=$((WAITED + 5))
        [ $WAITED -lt $MAX_WAIT ] && echo "  Still deleting... (${WAITED}s)" && sleep 5
    done
    
    if [ $WAITED -eq $MAX_WAIT ]; then
        echo "Note: Resource group deletion still in progress (check Azure portal)"
    fi
fi

# Remove env file
rm -f "$ENV_FILE"
echo "✓ Environment file removed"
echo "Done!"
