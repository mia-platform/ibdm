// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package k8s

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/mapper"
	"github.com/mia-platform/ibdm/internal/mappings"
)

const (
	// k8sMappingsSource is the source the internal Kubernetes mappings are bundled for.
	k8sMappingsSource = "k8s"
	// k8sItemAPIVersion is the apiVersion of every Kubernetes item that is not a relationship.
	k8sItemAPIVersion = "k8s.mia-platform.eu/v1"

	k8sURNPrefix       = "urn:mia-platform-catalog:k8s.mia-platform.eu:v1:"
	consoleClusterURN  = "urn:mia-platform-catalog:console.mia-platform.eu:v1:Cluster:"
	relationshipPartOf = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:part-of.mia-platform.eu"
	relationshipDepend = "urn:mia-platform-catalog:mia-platform.eu:v1:RelationshipType:dependency.mia-platform.eu"

	mappingNamespace = "my-namespace"
)

// mappingHost is the API server the identifiers are built from, without its scheme.
var mappingHost = strings.TrimPrefix(testAPIServer, "https://")

// k8sHash returns the hexadecimal SHA-256 of value, as the sha256sum template function does.
func k8sHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// k8sURN returns the Catalog URN of the Kubernetes item of kind with identifier.
func k8sURN(kind, identifier string) string {
	return k8sURNPrefix + kind + ":" + identifier
}

// k8sItemID returns the identifier of the item of kind (the lowercase data type) called name, in
// the namespace of the fixtures.
func k8sItemID(kind, name string) string {
	return k8sHash("k8s-" + mappingHost + "-" + kind + "-" + mappingNamespace + "-" + name)
}

// k8sNamespaceID returns the identifier of the namespace item called name.
func k8sNamespaceID(name string) string {
	return k8sHash(mappingHost + "-" + name)
}

// k8sClusterID returns the identifier of the cluster item.
func k8sClusterID() string {
	return k8sHash("k8s-" + mappingHost)
}

// k8sRelationship returns the relationship item or extra a mapping must render between the source
// and target URNs.
func k8sRelationship(sourceRef, relationshipType, targetRef string) mapper.ExtraMappedData {
	return mapper.ExtraMappedData{
		APIVersion: mappings.RelationshipsAPIVersion,
		ItemFamily: mappings.RelationshipsItemFamily,
		Identifier: k8sHash(sourceRef + "-" + relationshipType + "-" + targetRef),
		Spec:       map[string]any{"sourceRef": sourceRef, "targetRef": targetRef, "typeRef": relationshipType},
	}
}

// partOfNamespace returns the relationship between the item of catalogKind and the namespace of
// the fixtures.
func partOfNamespace(catalogKind, identifier string) mapper.ExtraMappedData {
	return k8sRelationship(k8sURN(catalogKind, identifier), relationshipPartOf, k8sURN("K8sNamespace", k8sNamespaceID(mappingNamespace)))
}

// loadK8sMapper builds the mapper of the internal Kubernetes mapping called name the way the CLI
// does, from the mappings bundled in the binary, and checks that it maps dataType.
func loadK8sMapper(t *testing.T, name, dataType string) (mapper.Mapper, *config.MappingConfig) {
	t.Helper()

	configs, err := mappings.ForSource(k8sMappingsSource)
	require.NoError(t, err)

	for _, mapping := range configs {
		if mapping.Name != name {
			continue
		}

		require.Equal(t, dataType, mapping.Type)
		templates := mapping.Mappings
		m, err := mapper.New(templates.Identifier, templates.Metadata, templates.Spec, templates.Extra, mapper.WithCreateIf(mapping.CreateIf))
		require.NoError(t, err)
		return m, mapping
	}

	require.FailNow(t, "internal k8s mapping not found", name)
	return nil, nil
}

// k8sRenderCase is the values a source builder emits and the item the bundled mapping must render
// out of them.
type k8sRenderCase struct {
	values     map[string]any
	identifier string
	title      any
	spec       map[string]any
	extras     []mapper.ExtraMappedData
}

// assertK8sMapping checks apiVersion, item family and the rendering of every case through the real
// mapper. Every source builder is shared by the upsert and the delete of an object, so each case
// also checks that a delete renders the same identifier and deletes the relationships the mapping
// declares with the cascade policy.
func assertK8sMapping(t *testing.T, name, dataType, itemFamily string, testCases map[string]k8sRenderCase) {
	t.Helper()

	m, mapping := loadK8sMapper(t, name, dataType)
	require.Equal(t, k8sItemAPIVersion, mapping.APIVersion)
	require.Equal(t, itemFamily, mapping.ItemFamily)

	for caseName, test := range testCases {
		t.Run(caseName, func(t *testing.T) {
			t.Parallel()

			output, extras, err := m.ApplyTemplates(test.values, mapper.ParentItemInfo{})
			require.NoError(t, err)
			require.Equal(t, test.identifier, output.Identifier)
			require.Equal(t, map[string]any{"title": test.title}, output.Metadata)
			require.Equal(t, test.spec, output.Spec)
			require.ElementsMatch(t, test.extras, extras)

			deleteIdentifier, deleteExtras, err := m.ApplyIdentifierTemplate(test.values)
			require.NoError(t, err)
			require.Equal(t, test.identifier, deleteIdentifier)
			require.Len(t, test.extras, len(mapping.Mappings.Extra))
			var cascading []mapper.ExtraMappedData
			for i, extra := range mapping.Mappings.Extra {
				if extra[config.DeletePolicyField] == config.DeletePolicyNone {
					continue
				}
				expected := test.extras[i]
				cascading = append(cascading, mapper.ExtraMappedData{APIVersion: expected.APIVersion, ItemFamily: expected.ItemFamily, Identifier: expected.Identifier})
			}
			require.ElementsMatch(t, cascading, deleteExtras)
		})
	}
}

// mappingNode returns a node with the given CPU capacity.
func mappingNode(name, cpu string, taints ...corev1.Taint) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.NodeSpec{Taints: taints},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
			NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.31.2", OSImage: "Ubuntu 24.04 LTS", KernelVersion: "6.8.0", Architecture: "amd64"},
		},
	}
}

func TestClustersMapping(t *testing.T) {
	t.Parallel()

	nodes := []corev1.Node{
		mappingNode("my-node-b", "2500m", corev1.Taint{Key: "dedicated", Value: "batch", Effect: corev1.TaintEffectNoSchedule}),
		mappingNode("my-node-a", "4"),
	}
	dependsOnK8sCluster := k8sRelationship(consoleClusterURN+k8sHash(mappingHost), relationshipDepend, k8sURN("K8sCluster", k8sClusterID()))

	assertK8sMapping(t, "clusters", clusterType, "k8sclusters", map[string]k8sRenderCase{
		"cluster with two nodes": {
			values:     clusterValues(testAPIServer, testClusterName, nodes),
			identifier: k8sClusterID(),
			title:      testClusterName,
			spec: map[string]any{
				"name":          testClusterName,
				"nodeCount":     2,
				"totalCPUCores": 6.5,
				"nodes": []any{
					map[string]any{
						"name": "my-node-a", "kubeletVersion": "v1.31.2", "osImage": "Ubuntu 24.04 LTS", "kernelVersion": "6.8.0",
						"architecture": "amd64", "cpuCapacity": 4, "taints": []any{},
					},
					map[string]any{
						"name": "my-node-b", "kubeletVersion": "v1.31.2", "osImage": "Ubuntu 24.04 LTS", "kernelVersion": "6.8.0",
						"architecture": "amd64", "cpuCapacity": 2.5,
						"taints": []any{map[string]any{"key": "dedicated", "value": "batch", "effect": "NoSchedule"}},
					},
				},
			},
			extras: []mapper.ExtraMappedData{dependsOnK8sCluster},
		},
		"cluster without nodes": {
			values:     clusterValues(testAPIServer, testClusterName, nil),
			identifier: k8sClusterID(),
			title:      testClusterName,
			spec:       map[string]any{"name": testClusterName, "nodeCount": 0, "totalCPUCores": 0, "nodes": []any{}},
			extras:     []mapper.ExtraMappedData{dependsOnK8sCluster},
		},
	})
}

// mappingNamespaceValues returns the values the source emits for a namespace called name.
func mappingNamespaceValues(t *testing.T, name string, labels map[string]string) map[string]any {
	t.Helper()

	namespace := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels, ResourceVersion: "42", UID: "00000000-0000-0000-0000-000000000001"},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
	values, err := namespaceValues(namespace, testAPIServer)
	require.NoError(t, err)
	return values
}

func TestNamespacesMapping(t *testing.T) {
	t.Parallel()

	partOfCluster := func(name string) mapper.ExtraMappedData {
		return k8sRelationship(k8sURN("K8sNamespace", k8sNamespaceID(name)), relationshipPartOf, k8sURN("K8sCluster", k8sClusterID()))
	}

	assertK8sMapping(t, "namespaces", namespaceType, "k8snamespaces", map[string]k8sRenderCase{
		"namespace with labels": {
			values:     mappingNamespaceValues(t, mappingNamespace, map[string]string{"team": "my-team", "kubernetes.io/metadata.name": mappingNamespace}),
			identifier: k8sNamespaceID(mappingNamespace),
			title:      mappingNamespace,
			spec: map[string]any{
				"name":   mappingNamespace,
				"labels": map[string]any{"team": "my-team", "kubernetes.io/metadata.name": mappingNamespace},
			},
			extras: []mapper.ExtraMappedData{partOfCluster(mappingNamespace)},
		},
		"namespace without labels": {
			values:     mappingNamespaceValues(t, "my-bare-namespace", nil),
			identifier: k8sNamespaceID("my-bare-namespace"),
			title:      "my-bare-namespace",
			spec:       map[string]any{"name": "my-bare-namespace", "labels": map[string]any{}},
			extras:     []mapper.ExtraMappedData{partOfCluster("my-bare-namespace")},
		},
	})
}

// unstructuredObject decodes a Kubernetes object the way the dynamic client does, so that numbers
// are int64 or float64 as at runtime.
func unstructuredObject(t *testing.T, raw string) *unstructured.Unstructured {
	t.Helper()

	obj := &unstructured.Unstructured{}
	require.NoError(t, obj.UnmarshalJSON([]byte(raw)))
	return obj
}
