// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/middleware/secretfilter"
	omcclient "github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/must-gather/omc-client"
)

func TestResourceToolsSecretRestriction(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "must-gather.logs"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Record every command so a denied call cannot silently reach omc.
	callsFile := filepath.Join(dir, "calls")
	t.Setenv("OMC_TEST_CALLS", callsFile)
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$OMC_TEST_CALLS\"\nif [ \"$1\" = get ]; then printf 'allowed-resource'; fi\n"
	if err := os.WriteFile(filepath.Join(dir, "omc"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	backend, err := omcclient.NewOmcClient()
	if err != nil {
		t.Fatal(err)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	server.AddReceivingMiddleware(secretfilter.BlockSecrets())
	(&MustGatherMCPServer{omcClient: backend}).AddTools(server)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := serverSession.Close(); err != nil {
			t.Error(err)
		}
	})
	consumer := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	session, err := consumer.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, kind := range []string{"Secret", "secrets.v1", "ConfigMap", "ExternalSecret"} {
		for _, tool := range []string{"must-gather-get-resource", "must-gather-list-resources"} {
			for _, namespace := range []string{"secrets", ""} {
				for _, format := range []string{"", "wide", "json", "yaml", "jsonpath={.metadata.name}"} {
					t.Run(kind+"/"+tool+"/"+namespace+"/"+format, func(t *testing.T) {
						args := map[string]any{"must_gather_path": dir, "kind": kind, "namespace": namespace, "output_type": format}
						if tool == "must-gather-get-resource" {
							args["name"] = "secrets"
						}
						if err := os.WriteFile(callsFile, nil, 0600); err != nil {
							t.Fatal(err)
						}
						result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
						if err != nil {
							t.Fatal(err)
						}
						encoded, err := json.Marshal(result)
						if err != nil {
							t.Fatal(err)
						}
						commands, err := os.ReadFile(callsFile)
						if err != nil {
							t.Fatal(err)
						}
						if kind == "Secret" || kind == "secrets.v1" {
							if !result.IsError || result.StructuredContent != nil || !strings.Contains(string(encoded), "access to Kubernetes Secret resources is not allowed") {
								t.Fatalf("expected Secret denial without structured content: %s", encoded)
							}
							if len(commands) != 0 {
								t.Fatalf("denied call reached omc: %s", commands)
							}
						} else if result.IsError || result.StructuredContent == nil || !strings.Contains(string(encoded), "allowed-resource") || !strings.Contains(string(commands), "get "+kind) {
							t.Fatalf("allowed resource failed: %s", encoded)
						}
					})
				}
			}
		}
	}
}
