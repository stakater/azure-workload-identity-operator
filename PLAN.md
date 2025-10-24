## WorkloadIdentity
This resource is used to create workload identity for any namespace.
#### API
- Credential, could be by using service account for an existing workload identity or a secret with azure credential
- It take relevant information to create a workload identity for example target namespace, service account name, permissions etc
- Permission have to be specific, perhaps we need to allow templating with inputs from secrets or configmap and use go template to replace the values. This is helpful when ASO output let say storageAccount name or id and we want to provide wi access to that storage account only

#### Reconcile
- Should work together with ASO operator. If it finds existing workload identity in azure it will create the required SA in the target ns
- It should have azure create policies. create, update, migrate. Create will create new, update will update existing, migrate will just use if its already exists in azure and only handle sa creation and sync
- It should have azure deletion policies: remove, keep. Remove will remove all created azure resources, keep will keep all azure resources

## coding structure
- controller should only handle orchestration of calling underlying services, handle status, conditions and efficient watching of resources using predicates. Only watch for relevant events
- Interactions towards azure should be done through helper client that initiates once and shared between all reconcile methods
- All azure resources that have been created by the reconciler client for a specific custom resource must be tagged with the operator name, cr name and namespace. When cr is deleted it should delete all azure resources that have been tagged if policy is delete. Multiple cr can use same resource for example resource group so we must tag that resource and when the last cr referenced it is deleted it should be deleted as well