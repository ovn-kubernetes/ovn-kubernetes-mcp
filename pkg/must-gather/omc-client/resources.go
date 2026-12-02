// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package omcclient

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	k8sTypes "github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/types"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/utils"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Without API discovery, reject qualified Secret names conservatively.
func denyOfflineSecretAccess(kind string) error {
	resource, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(kind)), ".")
	switch resource {
	case "secret", "secrets", "secretlist":
		return utils.ErrSecretAccess
	}
	return nil
}

// GetResource uses the omc command to get a resource. It will return an error if the
// must gather path is not valid or the resource is not found.
func (c *OmcClient) GetResource(ctx context.Context, mustGatherPath string, kind string, namespace, name string, outputParams k8sTypes.OutputParams) (string, error) {
	if err := denyOfflineSecretAccess(kind); err != nil {
		return "", err
	}
	// Validate the kind
	if err := validateKubernetesName(kind, false); err != nil {
		return "", fmt.Errorf("failed to validate kind: %w", err)
	}
	// Validate the name
	if err := validateKubernetesName(name, false); err != nil {
		return "", fmt.Errorf("failed to validate name: %w", err)
	}
	// Validate the namespace
	if err := validateKubernetesName(namespace, true); err != nil {
		return "", fmt.Errorf("failed to validate namespace: %w", err)
	}

	// Get lock on the omc client
	c.lock.Lock()
	defer c.lock.Unlock()

	// Use the must gather path
	err := c.useMustGather(ctx, mustGatherPath)
	if err != nil {
		return "", fmt.Errorf("failed to use must gather: %w", err)
	}

	// Set the arguments based on the resource
	args := []string{}
	// Append the kind argument and name argument
	args = append(args, "get", kind, name)
	// Append the namespace argument
	if namespace == "" {
		namespace = metav1.NamespaceDefault
	}
	args = append(args, "-n", namespace)
	// Append the output type arguments
	args = appendOutputTypeArgs(args, outputParams)

	// Get the resource from the omc command
	output, err := exec.CommandContext(ctx, c.commandPath, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("failed to get resource. output: %s, error: %w", string(output), err)
	}

	// If the output contains "No resources", return an error.
	if strings.Contains(strings.ToLower(string(output)), "no resources") {
		return "", fmt.Errorf("failed to get resource %s with name %s in namespace %s: %s", kind, name, namespace, string(output))
	}
	return string(output), nil
}

// ListResources uses the omc command to list resources. It will return an error if the
// must gather path is not valid.
func (c *OmcClient) ListResources(ctx context.Context, mustGatherPath string, kind string, namespace string, labelSelector string, outputParams k8sTypes.OutputParams) (string, error) {
	if err := denyOfflineSecretAccess(kind); err != nil {
		return "", err
	}
	// Validate the kind
	if err := validateKubernetesName(kind, false); err != nil {
		return "", fmt.Errorf("failed to validate kind: %w", err)
	}
	// Validate the namespace
	if err := validateKubernetesName(namespace, true); err != nil {
		return "", fmt.Errorf("failed to validate namespace: %w", err)
	}
	// Validate the label selector
	if err := validateLabelSelector(labelSelector); err != nil {
		return "", fmt.Errorf("failed to validate label selector: %w", err)
	}

	// Get lock on the omc client
	c.lock.Lock()
	defer c.lock.Unlock()

	// Use the must gather path
	err := c.useMustGather(ctx, mustGatherPath)
	if err != nil {
		return "", fmt.Errorf("failed to use must gather: %w", err)
	}

	// Set the arguments based on the resource
	args := []string{}
	// Append the kind argument
	args = append(args, "get", kind)
	// Append the label selector argument
	if labelSelector != "" {
		args = append(args, "-l", labelSelector)
	}
	// Append the output type arguments
	args = appendOutputTypeArgs(args, outputParams)
	// Append the namespace argument
	if namespace != "" {
		args = append(args, "-n", namespace)
	} else {
		args = append(args, "-A")
	}

	// Get the resources from the omc command
	output, err := exec.CommandContext(ctx, c.commandPath, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("failed to list resources. output: %s, error: %w", string(output), err)
	}

	// If the output contains "No resources", return an empty string.
	if strings.Contains(strings.ToLower(string(output)), "no resources") {
		// Format the output based on the output type.
		switch outputParams.OutputType {
		case k8sTypes.JSONOutputType:
			return `{
  "apiVersion": "v1",
  "kind": "List",
  "items": []
}`, nil
		case k8sTypes.YAMLOutputType:
			return `apiVersion: v1
kind: List
items: []`, nil
		default:
			return "", nil
		}
	}

	return string(output), nil
}

// appendOutputTypeArgs appends the output type arguments to the arguments.
func appendOutputTypeArgs(args []string, outputParams k8sTypes.OutputParams) []string {
	switch outputParams.OutputType {
	case k8sTypes.JSONOutputType:
		return append(args, "-o", "json")
	case k8sTypes.YAMLOutputType:
		return append(args, "-o", "yaml")
	case k8sTypes.WideOutputType:
		return append(args, "-o", "wide")
	}
	if strings.HasPrefix(string(outputParams.OutputType), string(k8sTypes.JSONPathOutputType)+"=") {
		return append(args, "-o", string(outputParams.OutputType))
	}
	return args
}
