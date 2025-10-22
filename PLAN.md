## Issuer
Will use root creadential, something like clientid secret to access azure with the right permissions from a secret. Since before issuer exists i'm not sure we can use workload identity where namespace is also important to add security.

#### For creating a new issuer we need to do the following
- Find the service account signing secrets in openshift where we can get the signing key. This should be specified by the user
- Use the key to generate a publickey
- Use azwi cli to generate documents and jwks
- Use az to create storage and blob to upload the documents and serve the issuer publicly
- Follow this doc for creating the documents https://azure.github.io/azure-workload-identity/docs/installation/self-managed-clusters/oidc-issuer/discovery-document.html
- Follow this doc for creating jwks https://azure.github.io/azure-workload-identity/docs/installation/self-managed-clusters/oidc-issuer/jwks.html

#### Issuer API
- User specify the secret for azure. Give it a good name
- User specify the secret containing the sa signing private key
- User specify azure resource group and required parameters for storage and blob creation
- User specify creation policy. override or replace
- User specify deletion policy. remove or keep

#### Issuer Controller
- Give controller rbac annotations to get secret, modify cluster Authentication in Openshift where it will set the serviceAccountIssuer once its created in azure
- Watch the secrets and perform reconcile routine to create Issuer, then update Authentication resurce
- Controller create a configmap to keep track of all created resources that can be use during deletion
- Any updates will always trigger a check. Only create issuer when absolutely necessary

### Issuer helper
- All interactions with Azure should be done using a job called issuer_job.yaml which is a go template
- issuer.go is the helper struct that load the template, fill in required information so controller can use it for executing any azure tasks