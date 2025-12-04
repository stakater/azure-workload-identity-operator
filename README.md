# Workload Identity Operator

An OpenShift operator for managing Azure Workload Identity integration, enabling secure authentication between OpenShift workloads and Azure services without storing credentials in pods.

> **Note**: This operator is designed and tested exclusively for OpenShift clusters. It is not supported on vanilla Kubernetes.

## Overview

The Workload Identity Operator simplifies the setup and management of Azure Workload Identity in OpenShift clusters. It automates the creation of OIDC issuers, Azure managed identities, federated credentials, and ServiceAccounts required for the [Azure Workload Identity webhook](https://azure.github.io/azure-workload-identity/docs/introduction.html) to function.

The operator provides three main Custom Resources:
- **Issuer**: Creates and manages OIDC issuer infrastructure in Azure
- **WorkloadIdentity**: Creates Azure managed identities, federated credentials, and ServiceAccounts
- **WorkloadIdentityOutput**: Bridges ASO (Azure Service Operator) outputs to create ServiceAccounts across namespaces

## Features

- 🔐 **OIDC Issuer Management**: Automatically creates Azure Storage Account and blob container for OIDC document hosting
- 🆔 **Managed Identity Creation**: Creates Azure User-Assigned Managed Identities with federated credentials
- 🔄 **Cross-Namespace Support**: Create ServiceAccounts in different namespaces from where resources are defined
- 🔗 **ASO Integration**: Seamlessly integrates with Azure Service Operator outputs
- 🎯 **Role Assignment**: Assign Azure RBAC roles to managed identities with template support
- 🧹 **Lifecycle Management**: Automatic cleanup of Azure resources with configurable deletion policies
- 📊 **Status Conditions**: Comprehensive status reporting with Kubernetes conditions
- 🔍 **Resource Watching**: Efficient event-driven reconciliation with predicates

## Use Cases

### 1. Multi-Tenant Workload Identity Setup
Deploy ASO resources in a privileged namespace while creating federated identities for tenant namespaces, enabling secure cross-namespace identity management.

### 2. Centralized Identity Management
Manage all Azure Workload Identity resources from a single operator, reducing operational overhead and ensuring consistent configuration.

### 3. GitOps-Friendly Identity Provisioning
Define identities declaratively in Git, enabling version control and automated deployment of identity configurations.

### 4. Dynamic Role Assignment
Use template-based role assignments that reference values from Secrets or ConfigMaps, enabling dynamic permission management.

## Architecture

The operator consists of three controllers:

```
┌─────────────────┐
│     Issuer      │ → Creates OIDC issuer (Storage Account + Blob Container)
└─────────────────┘
         │
         │ Provides issuer URL
         ▼
┌─────────────────┐
│ WorkloadIdentity│ → Creates Managed Identity + Federated Credential + SA
└─────────────────┘

┌─────────────────┐
│WorkloadIdentity │ → Creates ServiceAccount from ASO Secret/ConfigMap
│    Output       │   in target namespace (independent of WorkloadIdentity)
└─────────────────┘
         ▲
         │
         │ Reads from ASO Secret/ConfigMap
```

## Installation

### Prerequisites

- OpenShift 4.11+
- Azure Workload Identity webhook installed
- Azure credentials with appropriate permissions
- `oc` CLI configured to access your OpenShift cluster

### Using Operator Lifecycle Manager (OLM)

```bash
# Create subscription
oc apply -f - <<EOF
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: workload-identity-operator
  namespace: operators
spec:
  channel: alpha
  name: workload-identity-operator
  source: your-catalog-source
  sourceNamespace: openshift-marketplace
  installPlanApproval: Automatic
EOF
```

### Manual Installation

Install using OLM with CatalogSource and Subscription:

```bash
# Create CatalogSource
oc apply -f - <<EOF
apiVersion: operators.coreos.com/v1alpha1
kind: CatalogSource
metadata:
  name: workload-identity-operator-catalog
  namespace: openshift-marketplace
spec:
  sourceType: grpc
  image: ghcr.io/stakater/workload-identity-operator-catalog:v0.0.4
  displayName: Workload Identity Operator
  publisher: Stakater
EOF

# Create Subscription
oc apply -f - <<EOF
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: workload-identity-operator
  namespace: workload-identity-operator-system
spec:
  channel: alpha
  name: workload-identity-operator
  source: workload-identity-operator-catalog
  sourceNamespace: openshift-marketplace
  installPlanApproval: Automatic
EOF
```

## Quick Start

### 1. Create an Issuer

First, create an Issuer to set up the OIDC infrastructure:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: azure-credential
  namespace: workload-identity-operator
type: Opaque
stringData:
  AZURE_TENANT_ID: "your-tenant-id"
  AZURE_CLIENT_ID: "your-client-id"
  AZURE_CLIENT_SECRET: "your-client-secret"
  AZURE_SUBSCRIPTION_ID: "your-subscription-id"
---
apiVersion: v1
kind: Secret
metadata:
  name: sa-signing-key
  namespace: workload-identity-operator
type: Opaque
stringData:
  SERVICE_ACCOUNT_SIGNING_KEY: |
    -----BEGIN RSA PRIVATE KEY-----
    ...your service account signing key...
    -----END RSA PRIVATE KEY-----
---
apiVersion: workloadidentity.stakater.com/v1alpha1
kind: Issuer
metadata:
  name: example-issuer
  namespace: workload-identity-operator
spec:
  credential:
    secretCredential:
      secretName: azure-credential
  serviceAccountSigningSecret:
    secretName: sa-signing-key
    namespace: openshift-kube-apiserver
    keyMappings:
      SERVICE_ACCOUNT_SIGNING_KEY: "service-account.key"
  resourceGroup: "workload-identity-operator"
  storageAccountName: "wiissuer"
  blobContainerName: "oidc"
  location: "swedencentral"
  deletionPolicy: "remove"
```

Check the issuer status:

```bash
oc get issuer example-issuer -n workload-identity-operator
oc describe issuer example-issuer -n workload-identity-operator
```

### 2. Create a WorkloadIdentity

Create an Azure managed identity with federated credential:

```yaml
apiVersion: workloadidentity.stakater.com/v1alpha1
kind: Workloadidentity
metadata:
  name: my-workload-identity
  namespace: workload-identity-operator
spec:
  targetNamespace: "my-app"
  serviceAccountName: "workload-identity-sa"
  credential:
    secretCredential:
      secretName: azure-credential
  resourceGroup: "workload-identity-operator"
  location: "swedencentral"
  permissions:
    - name: "keyvault-contributor"
      roleDefinitionId: "/subscriptions/{{ .AZ_SUBSCRIPTION_ID }}/providers/Microsoft.Authorization/roleDefinitions/f25e0fa2-a7c8-4377-a976-54943a77a395"
      scope: "/subscriptions/{{ .AZ_SUBSCRIPTION_ID }}/resourceGroups/{{ .AZ_RESOURCE_GROUP }}"
      templateDataSources:
        secrets:
          - name: "aso-secrets"
            keys:
              - "AZ_SUBSCRIPTION_ID"
              - "AZ_RESOURCE_GROUP"
  deletionPolicy: "remove"
  issuerRef:
    name: "example-issuer"
    namespace: "workload-identity-operator"
```

### 3. Create a WorkloadIdentityOutput (ASO Integration)

Use ASO output to create a ServiceAccount in a different namespace. First, configure ASO's `UserAssignedIdentity` to output the identity details to a Secret or ConfigMap:

#### Option A: Using ASO Secret Output

```yaml
# ASO UserAssignedIdentity configured to output to Secret
apiVersion: managedidentity.azure.com/v1api20230131
kind: UserAssignedIdentity
metadata:
  name: my-managed-identity
  namespace: workload-identity-operator-system
spec:
  location: swedencentral
  operatorSpec:
    secrets:
      clientId:
        name: aso-wi
        key: AZURE_CLIENT_ID
      tenantId:
        name: aso-wi
        key: AZURE_TENANT_ID
---
# WorkloadIdentityOutput reads from ASO Secret output and creates SA in target namespace
apiVersion: workloadidentity.stakater.com/v1alpha1
kind: WorkloadIdentityOutput
metadata:
  name: workloadidentityoutput-sample
  namespace: workload-identity-operator-system
spec:
  source:
    kind: Secret
    name: aso-wi
  target:
    namespace: my-app
    serviceAccountName: workload-identity-sa-output
```

#### Option B: Using ASO ConfigMap Output

```yaml
# ASO UserAssignedIdentity configured to output to ConfigMap
apiVersion: managedidentity.azure.com/v1api20230131
kind: UserAssignedIdentity
metadata:
  name: my-managed-identity
  namespace: workload-identity-operator-system
spec:
  location: swedencentral
  operatorSpec:
    configMaps:
      clientId:
        name: aso-wi
        key: clientId
      tenantId:
        name: aso-wi
        key: tenantId
---
# WorkloadIdentityOutput reads from ASO ConfigMap output and creates SA in target namespace
apiVersion: workloadidentity.stakater.com/v1alpha1
kind: WorkloadIdentityOutput
metadata:
  name: workloadidentityoutput-sample-cm
  namespace: workload-identity-operator-system
spec:
  source:
    kind: ConfigMap
    name: aso-wi
  target:
    namespace: my-app
    serviceAccountName: workload-identity-sa-output-cm
```

**Key Points:**
- ASO's `UserAssignedIdentity` uses `operatorSpec.secrets` or `operatorSpec.configMaps` to configure output destinations
- The operator supports both ASO standard format (`AZURE_CLIENT_ID`, `AZURE_TENANT_ID`) and camelCase format (`clientId`, `tenantId`)
- The Secret/ConfigMap will be created in the same namespace as the ASO `UserAssignedIdentity` resource
- `WorkloadIdentityOutput` must be in the same namespace as the source Secret/ConfigMap
- For more details, see [ASO UserAssignedIdentity documentation](https://azure.github.io/azure-service-operator/reference/managedidentity/v1api20230131/)

## Development

### Prerequisites

- Go 1.21+
- kubebuilder
- Docker
- Access to an OpenShift cluster (for testing)

### Local Development Setup

```bash
# Clone the repository
git clone https://github.com/stakater/workload-identity-operator.git
cd workload-identity-operator

# Install dependencies
go mod download

# Run tests
make test

# Build the operator
make build

# Run locally (requires kubeconfig)
make run

# Generate manifests
make manifests
```

### Running Tests

```bash
# Run unit tests
go test ./...

# Run controller tests with envtest
make test

# Run with coverage
go test ./... -coverprofile=coverage.out
go tool cover -html=coverage.out
```

### Building and Pushing Images

```bash
# Build image
docker build -t quay.io/stakater/workload-identity-operator:latest .

# Push image
docker push quay.io/stakater/workload-identity-operator:latest
```

### Example: End-to-End Development Workflow

1. **Connect to your OpenShift cluster**:
   ```bash
   oc login <your-openshift-cluster-url>
   ```

2. **Install CRDs**:
   ```bash
   make install
   ```

3. **Run the operator locally**:
   ```bash
   make run
   ```

4. **In another terminal, create test resources**:
   ```bash
   oc apply -f config/samples/workloadidentity_v1alpha1_issuer.yaml
   oc apply -f config/samples/workloadidentity_v1alpha1_workloadidentityoutput.yaml
   ```

5. **Verify resources**:
   ```bash
   oc get issuers
   oc get workloadidentityoutputs
   oc get serviceaccounts -n <target-namespace>
   ```

## Configuration Reference

### Issuer Spec

| Field | Type | Required | Default | Description |
|-------|------|----------|---------|-------------|
| `credential` | `AzureCredential` | Yes | - | Azure authentication credentials |
| `serviceAccountSigningSecret` | `SecretReference` | Yes | - | Service account signing key secret |
| `resourceGroup` | `string` | No | `workload-identity-operator` | Azure resource group name |
| `storageAccountName` | `string` | No | `wiissuer` | Azure storage account name |
| `blobContainerName` | `string` | No | `oidc` | Blob container name |
| `location` | `string` | No | `swedencentral` | Azure region |
| `deletionPolicy` | `string` | No | `keep` | `remove` or `keep` Azure resources on deletion |

### WorkloadIdentity Spec

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `targetNamespace` | `string` | Yes | Namespace where ServiceAccount will be created |
| `serviceAccountName` | `string` | Yes | Name of the ServiceAccount |
| `credential` | `AzureCredential` | Yes | Azure authentication credentials |
| `permissions` | `[]WorkloadIdentityPermission` | No | Azure RBAC role assignments |
| `resourceGroup` | `string` | No | Azure resource group (default: `workload-identity-operator`) |
| `location` | `string` | No | Azure region (default: `swedencentral`) |
| `creationPolicy` | `string` | No | `create`, `update`, or `migrate` (default: `create`) |
| `deletionPolicy` | `string` | No | `remove` or `keep` (default: `remove`) |
| `issuerRef` | `IssuerReference` | Yes | Reference to Issuer resource |

### WorkloadIdentityOutput Spec

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `source.kind` | `string` | Yes | `Secret` or `ConfigMap` |
| `source.name` | `string` | Yes | Name of source Secret/ConfigMap (same namespace) |
| `target.namespace` | `string` | Yes | Target namespace for ServiceAccount |
| `target.serviceAccountName` | `string` | Yes | Name of ServiceAccount to create |

**Source Data Keys**: The source Secret/ConfigMap must contain either:
- ASO standard: `AZURE_CLIENT_ID` and `AZURE_TENANT_ID`
- camelCase: `clientId` and `tenantId`

## Troubleshooting

### Issuer Not Ready

```bash
# Check issuer status
oc describe issuer <issuer-name> -n <namespace>

# Check for events
oc get events -n <namespace> --sort-by='.lastTimestamp'

# Check operator logs
oc logs -n workload-identity-operator-system deployment/workload-identity-operator-controller-manager
```

Common issues:
- **Azure credentials invalid**: Verify Secret contains correct `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`
- **Storage account name conflict**: Storage account names must be globally unique
- **Insufficient permissions**: Service principal needs `Storage Account Contributor` and `Storage Blob Data Contributor` roles

### WorkloadIdentityOutput Not Creating ServiceAccount

```bash
# Check WorkloadIdentityOutput status
oc describe workloadidentityoutput <name> -n <namespace>

# Verify source Secret/ConfigMap exists
oc get secret <source-name> -n <namespace>
oc get configmap <source-name> -n <namespace>

# Check source data keys
oc get secret <source-name> -n <namespace> -o jsonpath='{.data}' | jq
```

Common issues:
- **Source not found**: Ensure Secret/ConfigMap exists in the same namespace
- **Missing keys**: Verify source contains `AZURE_CLIENT_ID`/`clientId` and `AZURE_TENANT_ID`/`tenantId`
- **Target namespace doesn't exist**: Create the target namespace first
- **ServiceAccount ownership conflict**: If SA exists with different owner labels, operator will report error

### ServiceAccount Annotations Not Applied

The operator continuously reconciles ServiceAccount annotations. If manually modified, they will be restored on the next reconciliation. To verify:

```bash
oc get serviceaccount <name> -n <namespace> -o yaml
```

Annotations should include:
- `azure.workload.identity/client-id`
- `azure.workload.identity/tenant-id`

## Known Issues

### Issuer Singleton Not Enforced

The `Issuer` resource should be a singleton in the cluster (only one Issuer should exist), as it manages cluster-wide OIDC infrastructure. However, the operator currently does not enforce this constraint. Multiple Issuer resources can be created, which may lead to:

- Multiple OIDC issuer endpoints
- Confusion about which issuer URL to use
- Potential conflicts in OpenShift cluster authentication configuration

**Workaround**: Manually ensure only one `Issuer` resource exists in your cluster. This will be enforced in a future release.

## Contributing

We welcome contributions! Please see our [Contributing Guide](CONTRIBUTING.md) for details.

1. Fork the repository
2. Create a feature branch (`git checkout -b feature/amazing-feature`)
3. Commit your changes (`git commit -m 'Add amazing feature'`)
4. Push to the branch (`git push origin feature/amazing-feature`)
5. Open a Pull Request

### Development Guidelines

- Follow Go best practices and conventions
- Add tests for new features
- Update documentation for API changes
- Ensure all tests pass (`make test`)
- Run linters (`make lint`)

## License

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

## Contact & Support

- **GitHub Issues**: [Report bugs or request features](https://github.com/stakater/workload-identity-operator/issues)
- **Documentation**: [Full documentation](https://github.com/stakater/workload-identity-operator/docs)
- **Stakater**: [Visit Stakater](https://stakater.com)

## Related Projects

- [Azure Workload Identity](https://azure.github.io/azure-workload-identity/)
- [Azure Service Operator](https://github.com/Azure/azure-service-operator)
- [Kubebuilder](https://book.kubebuilder.io/)
