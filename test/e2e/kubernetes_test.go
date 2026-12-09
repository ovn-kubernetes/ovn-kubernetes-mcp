// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8se2eframework "k8s.io/kubernetes/test/e2e/framework"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/types"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/test/e2e/utils"
)

var _ = Describe("Kubernetes Tools", func() {
	const (
		resourceGetToolName  = "resource-get"
		resourceListToolName = "resource-list"
		podLogsToolName      = "pod-logs"
	)

	fr := k8se2eframework.NewDefaultFramework("kubernetes-tools")

	Context("Secret resource access", func() {
		It("denies Secret data and metadata while allowing ConfigMaps", func(ctx SpecContext) {
			const marker = "dummy-secret-regression-marker"
			const denial = "access to Kubernetes Secret resources is not allowed"
			encodedMarker := base64.StdEncoding.EncodeToString([]byte(marker))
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

			// Use one SDK session to check both text and structured content for every format.
			var transport mcp.Transport
			if endpoint := os.Getenv(mcpServerURLEnvVar); endpoint != "" {
				transport = &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true}
			} else {
				transport = &mcp.CommandTransport{Command: exec.CommandContext(ctx, os.Getenv(mcpServerPathEnvVar), "--kubeconfig", os.Getenv(kubeconfigEnvVar))}
			}
			consumer := mcp.NewClient(&mcp.Implementation{Name: "secret-access-test", Version: "test"}, nil)
			session, err := consumer.Connect(ctx, transport, nil)
			Expect(err).NotTo(HaveOccurred())
			// Close the subprocess before Ginkgo cancels this spec's context.
			defer func() { Expect(session.Close()).To(Succeed()) }()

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
							scenario := fmt.Sprintf("%s %s namespace=%q format=%q", tool, kind, namespace, format)
							Expect(err == nil).To(BeTrue(), "%s: tool call failed", scenario)
							if kind == "Secret" {
								Expect(result.IsError).To(BeTrue(), "%s: expected denial", scenario)
								Expect(result.StructuredContent == nil).To(BeTrue(), "%s: unexpected structured content", scenario)
								Expect(len(result.Content)).To(Equal(1), scenario)
								message, ok := result.Content[0].(*mcp.TextContent)
								Expect(ok && message.Text == denial).To(BeTrue(), "%s: unexpected denial message", scenario)
								encoded, err := json.Marshal(result)
								Expect(err == nil).To(BeTrue(), "%s: could not encode response", scenario)
								body := string(encoded)
								Expect(strings.Contains(body, marker) || strings.Contains(body, encodedMarker)).To(BeFalse(), "%s: found Secret marker", scenario)
							} else {
								Expect(result.IsError).To(BeFalse(), scenario)
								Expect(result.StructuredContent).NotTo(BeNil())
							}
						}
					}
				}
			}
		})
	})

	Context("Get Resource", func() {
		// Replace Secret tests with ConfigMap
		It("should get a configmap from a namespace", func() {
			By("Creating a configmap")
			cmName := "test-configmap"
			err := kubeClient.Create(context.Background(), &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cmName,
					Namespace: fr.Namespace.Name,
				},
			})
			Expect(err).NotTo(HaveOccurred())

			By("Getting the configmap")
			output, err := mcpInspector.
				MethodCall(resourceGetToolName, map[string]any{
					"group":     "",
					"version":   "v1",
					"kind":      "ConfigMap",
					"namespace": fr.Namespace.Name,
					"name":      cmName,
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Checking the result")
			getResult := utils.UnmarshalCallToolResult[types.GetResourceResult](output)
			Expect(getResult.Resource.Name).To(Equal(cmName))
			Expect(getResult.Resource.Namespace).To(Equal(fr.Namespace.Name))
		})

		It("should get a configmap with JSON output type", func() {
			By("Creating a configmap with data")
			cmName := "test-configmap-json"
			data := map[string]string{
				"app.conf":  "debug=true",
				"db.config": "host=localhost",
			}
			err := kubeClient.Create(context.Background(), &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cmName,
					Namespace: fr.Namespace.Name,
				},
				Data: data,
			})
			Expect(err).NotTo(HaveOccurred())

			By("Getting the configmap with JSON output")
			output, err := mcpInspector.
				MethodCall(resourceGetToolName, map[string]any{
					"group":       "",
					"version":     "v1",
					"kind":        "ConfigMap",
					"namespace":   fr.Namespace.Name,
					"name":        cmName,
					"output_type": string(types.JSONOutputType),
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying the configmap data")
			getResult := utils.UnmarshalCallToolResult[types.GetResourceResult](output)
			var fetchedCM corev1.ConfigMap
			err = json.Unmarshal([]byte(getResult.Resource.Data), &fetchedCM)
			Expect(err).NotTo(HaveOccurred())
			Expect(fetchedCM.Data).To(Equal(data))
		})

		It("should get a pod with jsonTemplate to extract container image", func() {
			By("Creating a pod")
			podName := "test-pod"
			err := kubeClient.Create(context.Background(), &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      podName,
					Namespace: fr.Namespace.Name,
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:            "nginx",
							Image:           "nginx:alpine",
							SecurityContext: utils.RestrictedSecurityContext(),
						},
					},
				},
			})
			Expect(err).NotTo(HaveOccurred())

			By("Getting the pod with jsonTemplate to extract container image")
			output, err := mcpInspector.
				MethodCall(resourceGetToolName, map[string]any{
					"group":       "",
					"version":     "v1",
					"kind":        "Pod",
					"namespace":   fr.Namespace.Name,
					"name":        podName,
					"output_type": "jsonpath={.spec.containers[0].image}",
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying extracted container image")
			getResult := utils.UnmarshalCallToolResult[types.GetResourceResult](output)
			Expect(getResult.Resource.Data).To(ContainSubstring("nginx:alpine"))
		})

		It("should get a service from a namespace", func() {
			By("Creating a service")
			svcName := "test-service"
			err := kubeClient.Create(context.Background(), &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      svcName,
					Namespace: fr.Namespace.Name,
				},
				Spec: corev1.ServiceSpec{
					Selector: map[string]string{"app": "test"},
					Ports: []corev1.ServicePort{
						{Port: 80, Protocol: corev1.ProtocolTCP},
					},
				},
			})
			Expect(err).NotTo(HaveOccurred())

			By("Getting the service")
			output, err := mcpInspector.
				MethodCall(resourceGetToolName, map[string]any{
					"group":     "",
					"version":   "v1",
					"kind":      "Service",
					"namespace": fr.Namespace.Name,
					"name":      svcName,
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying service information")
			getResult := utils.UnmarshalCallToolResult[types.GetResourceResult](output)
			Expect(getResult.Resource.Name).To(Equal(svcName))
		})

		It("should get a deployment with YAML output type", func() {
			By("Creating a deployment")
			deployName := "test-deployment"
			replicas := int32(1)
			err := kubeClient.Create(context.Background(), &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      deployName,
					Namespace: fr.Namespace.Name,
				},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"app": "test"},
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{"app": "test"},
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:            "nginx",
									Image:           "nginx:alpine",
									SecurityContext: utils.RestrictedSecurityContext(),
								},
							},
						},
					},
				},
			})
			Expect(err).NotTo(HaveOccurred())

			By("Getting the deployment with YAML output")
			output, err := mcpInspector.
				MethodCall(resourceGetToolName, map[string]any{
					"group":       "apps",
					"version":     "v1",
					"kind":        "Deployment",
					"namespace":   fr.Namespace.Name,
					"name":        deployName,
					"output_type": string(types.YAMLOutputType),
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying YAML output contains correct deployment spec")
			getResult := utils.UnmarshalCallToolResult[types.GetResourceResult](output)

			var fetchedDeploy appsv1.Deployment
			err = yaml.Unmarshal([]byte(getResult.Resource.Data), &fetchedDeploy)
			Expect(err).NotTo(HaveOccurred())

			Expect(fetchedDeploy.Name).To(Equal(deployName))
			Expect(fetchedDeploy.Namespace).To(Equal(fr.Namespace.Name))
			Expect(*fetchedDeploy.Spec.Replicas).To(Equal(replicas))
			Expect(fetchedDeploy.Spec.Selector.MatchLabels).To(Equal(map[string]string{"app": "test"}))
			Expect(fetchedDeploy.Spec.Template.Spec.Containers).To(HaveLen(1))
			Expect(fetchedDeploy.Spec.Template.Spec.Containers[0].Name).To(Equal("nginx"))
			Expect(fetchedDeploy.Spec.Template.Spec.Containers[0].Image).To(Equal("nginx:alpine"))
		})
	})

	Context("List Resources", func() {
		It("should list configmaps from a namespace", func() {
			By("Creating 2 configmaps")
			cm1 := "test-cm-1"
			cm2 := "test-cm-2"
			testLabel := map[string]string{"test": "e2e-list-cm"}
			err := kubeClient.Create(context.Background(), &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cm1,
					Namespace: fr.Namespace.Name,
					Labels:    testLabel,
				},
			})
			Expect(err).NotTo(HaveOccurred())
			err = kubeClient.Create(context.Background(), &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cm2,
					Namespace: fr.Namespace.Name,
					Labels:    testLabel,
				},
			})
			Expect(err).NotTo(HaveOccurred())

			By("Listing configmaps with label selector")
			output, err := mcpInspector.
				MethodCall(resourceListToolName, map[string]any{
					"group":          "",
					"version":        "v1",
					"kind":           "ConfigMap",
					"namespace":      fr.Namespace.Name,
					"label_selector": "test=e2e-list-cm",
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying configmaps are listed")
			listResult := utils.UnmarshalCallToolResult[types.ListResourcesResult](output)
			Expect(listResult.Resources).To(HaveLen(2))
			cmNames := make([]string, len(listResult.Resources))
			for i, resource := range listResult.Resources {
				cmNames[i] = resource.Name
			}
			Expect(cmNames).To(ContainElement(cm1))
			Expect(cmNames).To(ContainElement(cm2))
		})

		It("should list resources with label selector", func() {
			By("Creating configmaps with labels")
			cm1 := "labeled-cm-1"
			cm2 := "labeled-cm-2"
			cm3 := "unlabeled-cm"

			// ConfigMaps with label
			for _, name := range []string{cm1, cm2} {
				err := kubeClient.Create(context.Background(), &corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Name:      name,
						Namespace: fr.Namespace.Name,
						Labels:    map[string]string{"env": "test"},
					},
				})
				Expect(err).NotTo(HaveOccurred())
			}

			// ConfigMap without label
			err := kubeClient.Create(context.Background(), &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cm3,
					Namespace: fr.Namespace.Name,
				},
			})
			Expect(err).NotTo(HaveOccurred())

			By("Listing configmaps with label selector")
			output, err := mcpInspector.
				MethodCall(resourceListToolName, map[string]any{
					"group":          "",
					"version":        "v1",
					"kind":           "ConfigMap",
					"namespace":      fr.Namespace.Name,
					"label_selector": "env=test",
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying only labeled configmaps are returned")
			listResult := utils.UnmarshalCallToolResult[types.ListResourcesResult](output)
			Expect(listResult.Resources).To(HaveLen(2))
			cmNames := make([]string, len(listResult.Resources))
			for i, resource := range listResult.Resources {
				cmNames[i] = resource.Name
			}
			Expect(cmNames).To(ContainElement(cm1))
			Expect(cmNames).To(ContainElement(cm2))
			Expect(cmNames).NotTo(ContainElement(cm3))
		})

		It("should list pods from a namespace", func() {
			By("Creating test pods")
			pod1 := "test-pod-1"
			pod2 := "test-pod-2"
			testLabel := map[string]string{"test": "e2e-list-pods"}
			for _, name := range []string{pod1, pod2} {
				err := kubeClient.Create(context.Background(), &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      name,
						Namespace: fr.Namespace.Name,
						Labels:    testLabel,
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name:            "nginx",
								Image:           "nginx:alpine",
								SecurityContext: utils.RestrictedSecurityContext(),
							},
						},
					},
				})
				Expect(err).NotTo(HaveOccurred())
			}

			By("Listing pods with label selector (resource-list queries API objects regardless of phase)")
			// Note: resource-list reads from Kubernetes API and doesn't require pods to be Running.
			// The tool lists API objects in any phase (Pending/Running/Failed/etc), so no wait needed.
			output, err := mcpInspector.
				MethodCall(resourceListToolName, map[string]any{
					"group":          "",
					"version":        "v1",
					"kind":           "Pod",
					"namespace":      fr.Namespace.Name,
					"label_selector": "test=e2e-list-pods",
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying pods are listed")
			listResult := utils.UnmarshalCallToolResult[types.ListResourcesResult](output)
			Expect(listResult.Resources).To(HaveLen(2))
			podNames := make([]string, len(listResult.Resources))
			for i, resource := range listResult.Resources {
				podNames[i] = resource.Name
			}
			Expect(podNames).To(ContainElement(pod1))
			Expect(podNames).To(ContainElement(pod2))
		})

		It("should list configmaps with JSON output type", func() {
			By("Creating configmaps with data")
			cm1 := "test-cm-json-1"
			cm2 := "test-cm-json-2"
			testLabel := map[string]string{"test": "e2e-json-cm"}

			for i, name := range []string{cm1, cm2} {
				err := kubeClient.Create(context.Background(), &corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Name:      name,
						Namespace: fr.Namespace.Name,
						Labels:    testLabel,
					},
					Data: map[string]string{
						"key": fmt.Sprintf("value%d", i+1),
					},
				})
				Expect(err).NotTo(HaveOccurred())
			}

			By("Listing configmaps with JSON output and label selector")
			output, err := mcpInspector.
				MethodCall(resourceListToolName, map[string]any{
					"group":          "",
					"version":        "v1",
					"kind":           "ConfigMap",
					"namespace":      fr.Namespace.Name,
					"label_selector": "test=e2e-json-cm",
					"output_type":    string(types.JSONOutputType),
				}).Execute()
			Expect(err).NotTo(HaveOccurred())
			Expect(output).NotTo(BeEmpty())

			By("Verifying JSON output contains configmap data")
			listResult := utils.UnmarshalCallToolResult[types.ListResourcesResult](output)
			Expect(listResult.Resources).To(HaveLen(2))

			// Each resource should have JSON data - parse and verify
			var foundNames []string
			for _, resource := range listResult.Resources {
				Expect(resource.Data).NotTo(BeEmpty())

				var cm corev1.ConfigMap
				err = json.Unmarshal([]byte(resource.Data), &cm)
				Expect(err).NotTo(HaveOccurred())
				foundNames = append(foundNames, cm.Name)
			}

			// Verify ConfigMap names are present
			Expect(foundNames).To(ContainElement(cm1))
			Expect(foundNames).To(ContainElement(cm2))
		})
	})

	Context("Pod Logs", func() {
		createLoggingPod := func(podName string) {
			By("Creating a pod that generates logs")
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      podName,
					Namespace: fr.Namespace.Name,
				},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:    "logger",
							Image:   "busybox:1.36",
							Command: []string{"/bin/sh", "-c"},
							Args: []string{
								"for i in 1 2 3 4 5 6 7 8 9 10; do echo 'Log line '$i; sleep 1; done; sleep 30",
							},
							SecurityContext: utils.RestrictedSecurityContext(),
						},
					},
				},
			}
			err := kubeClient.Create(context.Background(), pod)
			Expect(err).NotTo(HaveOccurred())

			By("Waiting for pod to be running")
			Eventually(func() bool {
				err := kubeClient.Get(context.Background(), client.ObjectKey{
					Namespace: fr.Namespace.Name,
					Name:      podName,
				}, pod)
				if err != nil {
					return false
				}
				return pod.Status.Phase == corev1.PodRunning
			}, 60*time.Second, 2*time.Second).Should(BeTrue())
		}

		waitForLogs := func(podName string, extraArgs map[string]any, ready ...func(types.GetPodLogsResult) bool) types.GetPodLogsResult {
			args := map[string]any{
				"namespace": fr.Namespace.Name,
				"name":      podName,
			}
			maps.Copy(args, extraArgs)
			check := func(r types.GetPodLogsResult) bool { return len(r.Logs) > 0 }
			if len(ready) > 0 && ready[0] != nil {
				check = ready[0]
			}
			var result types.GetPodLogsResult
			Eventually(func() bool {
				output, err := mcpInspector.
					MethodCall(podLogsToolName, args).Execute()
				if err != nil || len(output) == 0 {
					return false
				}
				result = utils.UnmarshalCallToolResult[types.GetPodLogsResult](output)
				return check(result)
			}, 30*time.Second, 2*time.Second).Should(BeTrue())
			return result
		}

		It("should get logs from a running pod", func() {
			podName := "logging-pod"
			createLoggingPod(podName)

			By("Waiting for logs to be available")
			logsResult := waitForLogs(podName, nil)

			By("Verifying logs are returned")
			Expect(logsResult.Logs).NotTo(BeEmpty())
		})

		It("should get logs with tail parameter", func() {
			podName := "tail-logs-pod"
			createLoggingPod(podName)

			By("Waiting for all log lines to be generated")
			tailResult := waitForLogs(podName, map[string]any{"tail": 5}, func(r types.GetPodLogsResult) bool {
				return len(r.Logs) == 5 && strings.Contains(r.Logs[len(r.Logs)-1], "Log line 10")
			})

			By("Verifying tail returns the last 5 lines")
			Expect(len(tailResult.Logs)).To(Equal(5))
			Expect(tailResult.Logs[len(tailResult.Logs)-1]).To(ContainSubstring("Log line 10"))
			Expect(tailResult.Logs[0]).NotTo(ContainSubstring("Log line 1"))
		})
	})

	Context("validation errors", func() {
		DescribeTable("should reject invalid Kubernetes tool inputs",
			func(toolName string, toolArgs map[string]any, wantError string) {
				utils.ExpectToolError(mcpInspector, toolName, toolArgs, wantError)
			},
			Entry("resource-get missing version", resourceGetToolName, map[string]any{
				"kind": "ConfigMap",
				"name": "test",
			}, "version"),
			Entry("resource-get missing kind", resourceGetToolName, map[string]any{
				"version": "v1",
				"name":    "test",
			}, "kind"),
			Entry("resource-get missing name", resourceGetToolName, map[string]any{
				"version": "v1",
				"kind":    "ConfigMap",
			}, "name"),
			Entry("resource-get invalid output_type", resourceGetToolName, map[string]any{
				"version":     "v1",
				"kind":        "ConfigMap",
				"name":        "test",
				"output_type": "invalid_format",
			}, "invalid output_type"),
			Entry("resource-get invalid jsonpath template", resourceGetToolName, map[string]any{
				"version":     "v1",
				"kind":        "ConfigMap",
				"name":        "test",
				"output_type": "jsonpath={.invalid[[",
			}, "invalid json_path_template"),
			Entry("resource-list missing version", resourceListToolName, map[string]any{
				"kind": "ConfigMap",
			}, "version"),
			Entry("resource-list missing kind", resourceListToolName, map[string]any{
				"version": "v1",
			}, "kind"),
			Entry("resource-list invalid output_type", resourceListToolName, map[string]any{
				"version":     "v1",
				"kind":        "ConfigMap",
				"output_type": "invalid_format",
			}, "invalid output_type"),
		)
	})
})
