#!/bin/bash

# Auto-detect values from catalog directory if not provided
CATALOG_DIR_PATH="${3:-catalog}"

# Load configuration from org.cfg if available
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ -f "$SCRIPT_DIR/org.cfg" ]]; then
    source "$SCRIPT_DIR/org.cfg"
fi

# Extract operator name from package.yaml
OPERATOR_NAME=$(grep "name:" "$CATALOG_DIR_PATH/package.yaml" | sed 's/.*name: *//' | tr -d ' ')

# Extract version from channels.yaml
VERSION=$(grep -A 10 "entries:" "$CATALOG_DIR_PATH/channels.yaml" | grep "name:" | sed 's/.*name: *//' | sed 's/.*\.v//' | head -1)

# Use provided docker repo or default from config
DOCKER_REPO="${1:-$DOCKER_REPO_BASE}"

# Get entries and iterate (without yq)
CHANNEL_BUNDLES=$(grep -A 10 "entries:" "$CATALOG_DIR_PATH"/channels.yaml | grep "name:" | sed 's/.*name: *//' | grep -v '^---$' | sort | uniq)

# Clean up files
rm -rf "$CATALOG_DIR_PATH"/bundles.yaml
rm -rf "$CATALOG_DIR_PATH"/release/index.yaml

echo " catalog build start"
SHOULD_RELEASE="false"
for item in $CHANNEL_BUNDLES; do
  # Setup bundle from entries
  latest="${OPERATOR_NAME}.v${VERSION}"
  if [ -n "$GIT_TAG" ] && [ "$latest" == "$item" ]; then
      bundle="${OPERATOR_NAME}-bundle:v${VERSION}${GIT_TAG}"
  else
      bundle="${OPERATOR_NAME}-bundle:v${VERSION}"
  fi

  # Check if next release is defined in any channel
  if [ "$latest" == "$item" ]; then
      SHOULD_RELEASE="true"
  fi

  # Only render if the bundle image exists (skip for now since we don't have built images)
  echo "   >> would render $DOCKER_REPO/$bundle >> $CATALOG_DIR_PATH/bundles.yaml"
  echo "# Bundle: $DOCKER_REPO/$bundle" >> "$CATALOG_DIR_PATH"/bundles.yaml
done

# Build catalog index if there should be a release (without yq)
  if [ ${SHOULD_RELEASE} = "true" ]; then
      mkdir -p "$CATALOG_DIR_PATH"/release
      # Concatenate files with YAML separator
      echo "---" > "$CATALOG_DIR_PATH"/release/index.yaml
      cat "$CATALOG_DIR_PATH"/package.yaml >> "$CATALOG_DIR_PATH"/release/index.yaml
      echo "---" >> "$CATALOG_DIR_PATH"/release/index.yaml
      cat "$CATALOG_DIR_PATH"/channels.yaml >> "$CATALOG_DIR_PATH"/release/index.yaml
      echo "---" >> "$CATALOG_DIR_PATH"/release/index.yaml
      cat "$CATALOG_DIR_PATH"/bundles.yaml >> "$CATALOG_DIR_PATH"/release/index.yaml
      echo "  >> created index >> $CATALOG_DIR_PATH/release/index.yaml"
  else
      echo "  >> release is not defined in ${CATALOG_DIR_PATH}/channels.yaml, will not create catalog index"
  fi

#rm -rf "$CATALOG_DIR_PATH"/bundles.yaml
echo " catalog build done!"
