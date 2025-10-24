package utils

import (
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// MockObject implements client.Object interface for testing
type MockObject struct {
	metav1.TypeMeta
	metav1.ObjectMeta
}

func NewMockObject(name, namespace, kind string) *MockObject {
	return &MockObject{
		TypeMeta: metav1.TypeMeta{
			Kind: kind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
	}
}

func (m *MockObject) DeepCopyObject() runtime.Object {
	return &MockObject{
		TypeMeta:   m.TypeMeta,
		ObjectMeta: *m.ObjectMeta.DeepCopy(),
	}
}

var _ = Describe("Azure Tag Tests", func() {
	Context("AddResourceTags", func() {
		It("should add tags to nil map", func() {
			obj := NewMockObject("test-wi", "default", "WorkloadIdentity")

			// Test adding tags to nil map
			tags := AddResourceTags(nil, obj)

			Expect(*tags["created-by"]).To(Equal(OperatorName))
			Expect(*tags["created-for"]).To(Equal("WorkloadIdentity"))
			Expect(*tags["used-by"]).To(Equal("test-wi/default"))
		})

		It("should add multiple objects to tags", func() {
			obj1 := NewMockObject("wi-1", "default", "WorkloadIdentity")
			obj2 := NewMockObject("wi-2", "production", "WorkloadIdentity")

			// Add first object
			tags := AddResourceTags(nil, obj1)

			// Add second object
			tags = AddResourceTags(tags, obj2)

			Expect(*tags["created-by"]).To(Equal(OperatorName))
			Expect(*tags["created-for"]).To(Equal("WorkloadIdentity"))
			Expect(*tags["used-by"]).To(Equal("wi-1/default,wi-2/production"))
		})
	})

	Context("RemoveResourceTags", func() {
		It("should remove objects from tags", func() {
			obj1 := NewMockObject("wi-1", "default", "WorkloadIdentity")
			obj2 := NewMockObject("wi-2", "production", "WorkloadIdentity")

			// Start with two objects
			tags := map[string]*string{
				"created-by":  to.Ptr(OperatorName),
				"created-for": to.Ptr("WorkloadIdentity"),
				"used-by":     to.Ptr("wi-1/default,wi-2/production"),
			}

			// Remove one object
			tags = RemoveResourceTags(tags, obj1)

			Expect(*tags["created-by"]).To(Equal(OperatorName))
			Expect(*tags["created-for"]).To(Equal("WorkloadIdentity"))
			Expect(*tags["used-by"]).To(Equal("wi-2/production"))

			// Remove last object
			tags = RemoveResourceTags(tags, obj2)
			Expect(tags).To(BeNil())
		})
	})

	Context("IsTagUsed", func() {
		It("should return true for used resource", func() {
			tags := map[string]*string{
				"used-by": to.Ptr("wi1/ns1"),
			}
			result := IsTagUsed(tags)
			Expect(result).To(BeTrue())
		})

		It("should return false for unused resource", func() {
			tags := map[string]*string{
				"created-by": to.Ptr(OperatorName),
			}
			result := IsTagUsed(tags)
			Expect(result).To(BeFalse())
		})

		It("should return false for nil tags", func() {
			result := IsTagUsed(nil)
			Expect(result).To(BeFalse())
		})
	})

	Context("IsResourceManagedByOperator", func() {
		It("should return true for managed by operator", func() {
			tags := map[string]*string{
				"created-by": to.Ptr(OperatorName),
			}
			result := IsResourceManagedByOperator(tags)
			Expect(result).To(BeTrue())
		})

		It("should return false for not managed by operator", func() {
			tags := map[string]*string{
				"created-by": to.Ptr("other-operator"),
			}
			result := IsResourceManagedByOperator(tags)
			Expect(result).To(BeFalse())
		})

		It("should return false for nil tags", func() {
			result := IsResourceManagedByOperator(nil)
			Expect(result).To(BeFalse())
		})
	})

	Context("GetResourceType", func() {
		It("should return resource type from tags", func() {
			tags := map[string]*string{
				"created-for": to.Ptr("WorkloadIdentity"),
			}

			result := GetResourceType(tags)
			Expect(result).To(Equal("WorkloadIdentity"))
		})
	})

	Context("GetUsedByObjects", func() {
		It("should return objects from normal format", func() {
			tags := map[string]*string{
				"used-by": to.Ptr("wi1/ns1,wi2/ns2"),
			}
			result := GetUsedByObjects(tags)
			Expect(result).To(Equal([]string{"wi1/ns1", "wi2/ns2"}))
		})

		It("should return empty slice for compact format", func() {
			tags := map[string]*string{
				"used-by": to.Ptr("5-crs:wi1/ns1...wi5/ns5"),
			}
			result := GetUsedByObjects(tags)
			Expect(result).To(Equal([]string{})) // Can't extract from compact format
		})

		It("should return empty slice for nil tags", func() {
			result := GetUsedByObjects(nil)
			Expect(result).To(Equal([]string{}))
		})
	})

	Context("Azure Tag Length Handling", func() {
		It("should use compact format for many objects", func() {
			// Test with many objects to trigger compact format
			var objects []*MockObject
			for i := 0; i < 30; i++ {
				objects = append(objects, NewMockObject(
					fmt.Sprintf("wi-%d", i),
					fmt.Sprintf("ns-%d", i),
					"WorkloadIdentity",
				))
			}

			// Add all objects
			var tags map[string]*string
			for _, obj := range objects {
				tags = AddResourceTags(tags, obj)
			}

			// Should use compact format due to length
			usedBy := *tags["used-by"]
			Expect(len(usedBy)).To(BeNumerically("<=", AzureTagValueMaxLength))
			Expect(isCompactUsedByTag(usedBy)).To(BeTrue())
			Expect(usedBy).To(ContainSubstring("-crs"))
		})
	})

	Context("IsCompactUsedByTag", func() {
		It("should return true for compact format", func() {
			result := isCompactUsedByTag("5-crs:wi1/ns1...wi5/ns5")
			Expect(result).To(BeTrue())
		})

		It("should return false for normal format", func() {
			result := isCompactUsedByTag("wi1/ns1,wi2/ns2")
			Expect(result).To(BeFalse())
		})

		It("should return false for single object", func() {
			result := isCompactUsedByTag("wi1/ns1")
			Expect(result).To(BeFalse())
		})

		It("should return false for count only", func() {
			result := isCompactUsedByTag("10-crs")
			Expect(result).To(BeFalse()) // This is not compact format, it's just a count
		})
	})
})
