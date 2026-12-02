// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8se2eframework "k8s.io/kubernetes/test/e2e/framework"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/utils"
)

var _ = Describe("Kubernetes Secret access restriction", func() {
	fr := k8se2eframework.NewDefaultFramework("secret-access")

	It("denies Secret data and metadata while allowing ConfigMaps", func(ctx SpecContext) {
		const marker = "dummy-secret-regression-marker"
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "dummy-secret", Namespace: fr.Namespace.Name},
			Data:       map[string][]byte{"marker": []byte(marker)},
		}
		Expect(kubeClient.Create(ctx, secret)).To(Succeed())
		// Prove the test credentials can read the fixture before testing MCP.
		Expect(kubeClient.Get(ctx, client.ObjectKeyFromObject(secret), &corev1.Secret{})).To(Succeed())
		configMap := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "allowed-configmap", Namespace: fr.Namespace.Name},
			Data:       map[string]string{"marker": "allowed"},
		}
		Expect(kubeClient.Create(ctx, configMap)).To(Succeed())

		// Use the SDK so tool errors can be inspected independently of the
		// Inspector CLI's exit status. Support the same two modes as the suite.
		var transport mcp.Transport
		if endpoint := os.Getenv(mcpServerURLEnvVar); endpoint != "" {
			transport = &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true}
		} else {
			transport = &mcp.CommandTransport{Command: exec.CommandContext(ctx, os.Getenv(mcpServerPathEnvVar), "--kubeconfig", os.Getenv(kubeconfigEnvVar))}
		}
		consumer := mcp.NewClient(&mcp.Implementation{Name: "secret-access-test", Version: "test"}, nil)
		session, err := consumer.Connect(ctx, transport, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(session.Close)

		for _, kind := range []string{"Secret", "ConfigMap"} {
			for _, tool := range []string{"resource-get", "resource-list"} {
				for _, namespace := range []string{fr.Namespace.Name, ""} {
					if tool == "resource-get" && namespace == "" {
						continue // The fixture is in the framework namespace.
					}
					for _, format := range []string{"", "wide", "json", "yaml", "jsonpath={.metadata.name}"} {
						args := map[string]any{"version": "v1", "kind": kind, "namespace": namespace, "output_type": format}
						if tool == "resource-get" {
							args["name"] = secret.Name
							if kind == "ConfigMap" {
								args["name"] = configMap.Name
							}
						} else if strings.HasPrefix(format, "jsonpath=") {
							args["output_type"] = "jsonpath={.items[*].metadata.name}"
						}
						result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
						Expect(err).NotTo(HaveOccurred())
						encoded, err := json.Marshal(result)
						Expect(err).NotTo(HaveOccurred())
						if kind == "Secret" {
							Expect(result.IsError).To(BeTrue(), "%s", encoded)
							Expect(string(encoded)).To(ContainSubstring(utils.ErrSecretAccess.Error()))
							Expect(result.StructuredContent).To(BeNil())
							Expect(string(encoded)).NotTo(ContainSubstring(marker))
							Expect(string(encoded)).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString([]byte(marker))))
						} else {
							Expect(result.IsError).To(BeFalse(), "%s", encoded)
							Expect(result.StructuredContent).NotTo(BeNil())
						}
					}
				}
			}
		}
	})
})
