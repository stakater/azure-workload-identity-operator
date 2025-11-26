package utils

import (
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// AzureTagValueMaxLength is the maximum length for Azure tag values (256 characters)
	// We use 250 to leave some buffer for safety
	AzureTagValueMaxLength = 250

	// OperatorName is the constant name for the workload identity operator
	OperatorName = "workload-identity-operator"
)

// AddResourceTags adds tags for a resource used by a specific object
func AddResourceTags(tags map[string]*string, obj client.Object) map[string]*string {
	if tags == nil {
		tags = make(map[string]*string)
	}

	// Get resource type from object
	resourceType := obj.GetObjectKind().GroupVersionKind().Kind

	// Add the object to the used-by list
	objRef := fmt.Sprintf("%s/%s", obj.GetName(), obj.GetNamespace())
	usedBy := getStringValue(tags, "used-by")

	if usedBy == "" {
		// First object using this resource
		usedBy = objRef
	} else {
		// Add to existing list
		usedBy = usedBy + "," + objRef
	}

	// Check if we need compact format due to length
	if len(usedBy) > AzureTagValueMaxLength {
		usedBy = createCompactUsedByTag(parseUsedByList(usedBy))
	}

	return map[string]*string{
		"created-by":  to.Ptr(OperatorName),
		"created-for": to.Ptr(resourceType),
		"used-by":     to.Ptr(usedBy),
	}
}

// RemoveResourceTags removes tags for a resource no longer used by an object
func RemoveResourceTags(tags map[string]*string, obj client.Object) map[string]*string {
	if tags == nil {
		return nil
	}

	objRef := fmt.Sprintf("%s/%s", obj.GetName(), obj.GetNamespace())
	usedBy := getStringValue(tags, "used-by")

	if usedBy == "" {
		return nil
	}

	// Handle compact format
	if isCompactUsedByTag(usedBy) {
		// For compact format, we can't easily remove individual items
		// Return nil to indicate the resource should be cleaned up
		return nil
	}

	// Parse and remove the object reference
	usedByList := strings.Split(usedBy, ",")
	var newUsedByList []string

	for _, item := range usedByList {
		if strings.TrimSpace(item) != objRef {
			newUsedByList = append(newUsedByList, strings.TrimSpace(item))
		}
	}

	// If no objects left, return nil
	if len(newUsedByList) == 0 {
		return nil
	}

	// Rebuild the used-by string
	newUsedBy := strings.Join(newUsedByList, ",")

	// Check if we need compact format
	if len(newUsedBy) > AzureTagValueMaxLength {
		newUsedBy = createCompactUsedByTag(parseUsedByList(newUsedBy))
	}

	return map[string]*string{
		"created-by":  to.Ptr(OperatorName),
		"created-for": to.Ptr(getStringValue(tags, "created-for")),
		"used-by":     to.Ptr(newUsedBy),
	}
}

// IsTagUsed checks if a resource is used by any objects
func IsTagUsed(tags map[string]*string) bool {
	if tags == nil {
		return false
	}

	usedBy := getStringValue(tags, "used-by")
	return usedBy != ""
}

// IsResourceManagedByOperator checks if a resource is managed by the workload identity operator
func IsResourceManagedByOperator(tags map[string]*string) bool {
	if tags == nil {
		return false
	}

	createdBy := getStringValue(tags, "created-by")
	return createdBy == OperatorName
}

// GetResourceType returns the type of resource from tags
func GetResourceType(tags map[string]*string) string {
	return getStringValue(tags, "created-for")
}

// GetUsedByObjects returns the list of objects using this resource
func GetUsedByObjects(tags map[string]*string) []string {
	usedBy := getStringValue(tags, "used-by")
	if usedBy == "" {
		return []string{}
	}

	// Handle compact format
	if isCompactUsedByTag(usedBy) {
		// For compact format, we can't extract individual objects
		return []string{}
	}

	// Parse comma-separated list
	usedByList := strings.Split(usedBy, ",")
	result := make([]string, 0, len(usedByList))
	for _, item := range usedByList {
		result = append(result, strings.TrimSpace(item))
	}

	return result
}

// Helper functions

func getStringValue(m map[string]*string, key string) string {
	if val, exists := m[key]; exists && val != nil {
		return *val
	}
	return ""
}

func parseUsedByList(usedBy string) []string {
	if usedBy == "" {
		return []string{}
	}

	usedByList := strings.Split(usedBy, ",")
	result := make([]string, 0, len(usedByList))
	for _, item := range usedByList {
		result = append(result, strings.TrimSpace(item))
	}
	return result
}

func createCompactUsedByTag(usedByList []string) string {
	if len(usedByList) == 0 {
		return ""
	}

	if len(usedByList) == 1 {
		return usedByList[0]
	}

	// Format: "N-crs:first/ns...last/ns"
	first := usedByList[0]
	last := usedByList[len(usedByList)-1]

	compact := fmt.Sprintf("%d-crs:%s...%s", len(usedByList), first, last)

	// If even the compact format is too long, use just the count
	if len(compact) > AzureTagValueMaxLength {
		return fmt.Sprintf("%d-crs", len(usedByList))
	}

	return compact
}

func isCompactUsedByTag(usedBy string) bool {
	return strings.Contains(usedBy, "-crs:")
}
