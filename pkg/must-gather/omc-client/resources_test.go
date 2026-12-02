// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package omcclient

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	k8sTypes "github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/types"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/utils"
)

func TestSecretResourcesDeniedBeforeOmc(t *testing.T) {
	// An unusable client and archive prove denial happens before any command or
	// filesystem access, for both get and list, including metadata-only output.
	client := &OmcClient{commandPath: "/nonexistent/omc"}
	for _, kind := range []string{"Secret", "secret", "secrets", "SeCrEtS", "SecretList", "secrets.v1", "secrets.v1.core", "secret.example.com"} {
		for _, format := range []k8sTypes.OutputType{"", "wide", "json", "yaml", "jsonpath={.metadata.name}"} {
			t.Run(kind+"/"+string(format), func(t *testing.T) {
				params := k8sTypes.OutputParams{OutputType: format}
				output, err := client.GetResource(context.Background(), "/nonexistent/archive", kind, "default", "example", params)
				if !errors.Is(err, utils.ErrSecretAccess) || output != "" {
					t.Fatalf("get returned output=%q error=%v", output, err)
				}
				for _, namespace := range []string{"default", ""} {
					output, err = client.ListResources(context.Background(), "/nonexistent/archive", kind, namespace, "", params)
					if !errors.Is(err, utils.ErrSecretAccess) || output != "" {
						t.Fatalf("list returned output=%q error=%v", output, err)
					}
				}
			})
		}
	}
}

func TestNonSecretResourcesReachOmc(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "must-gather.logs"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(dir, "omc")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nif [ \"$1\" = get ]; then printf 'allowed'; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	client := &OmcClient{commandPath: command}
	for _, kind := range []string{"Pod", "ConfigMap", "Deployment", "ExternalSecret", "secretstores.external-secrets.io"} {
		t.Run(kind, func(t *testing.T) {
			output, err := client.GetResource(context.Background(), dir, kind, "secrets", "secrets", k8sTypes.OutputParams{})
			if err != nil || output != "allowed" {
				t.Fatalf("get returned output=%q error=%v", output, err)
			}
			output, err = client.ListResources(context.Background(), dir, kind, "", "", k8sTypes.OutputParams{})
			if err != nil || output != "allowed" {
				t.Fatalf("list returned output=%q error=%v", output, err)
			}
		})
	}
}
