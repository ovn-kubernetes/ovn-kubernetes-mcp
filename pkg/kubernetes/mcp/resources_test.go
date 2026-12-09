// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/client"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/middleware/secretfilter"
	"k8s.io/client-go/rest"
)

// resourceTransport supplies discovery and resource responses without a cluster.
// Secret responses deliberately contain data: middleware must prevent the read.
type resourceTransport struct {
	secretReads  atomic.Int32
	customReads  atomic.Int32
	allowedReads atomic.Int32
}

func (r *resourceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	switch req.URL.Path {
	case "/api":
		body = `{"kind":"APIVersions","versions":["v1"]}`
	case "/apis":
		body = `{"kind":"APIGroupList","groups":[{"name":"example.com","versions":[{"groupVersion":"example.com/v1","version":"v1"}],"preferredVersion":{"groupVersion":"example.com/v1","version":"v1"}}]}`
	case "/api/v1":
		body = `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"secrets","kind":"Secret","namespaced":true,"verbs":["get","list"]},{"name":"configmaps","kind":"ConfigMap","namespaced":true,"verbs":["get","list"]},{"name":"pods","kind":"Pod","namespaced":true,"verbs":["get","list"]}]}`
	case "/apis/example.com/v1":
		body = `{"kind":"APIResourceList","groupVersion":"example.com/v1","resources":[{"name":"secrets","kind":"Secret","namespaced":true,"verbs":["get","list"]}]}`
	default:
		apiVersion := "v1"
		kind := "ConfigMap"
		switch {
		case strings.HasPrefix(req.URL.Path, "/apis/example.com/v1/") && strings.Contains(req.URL.Path, "/secrets"):
			r.customReads.Add(1)
			apiVersion, kind = "example.com/v1", "Secret"
		case strings.HasPrefix(req.URL.Path, "/api/v1/") && strings.Contains(req.URL.Path, "/secrets"):
			r.secretReads.Add(1)
			kind = "Secret"
		case strings.Contains(req.URL.Path, "/pods"):
			r.allowedReads.Add(1)
			kind = "Pod"
		case strings.Contains(req.URL.Path, "/configmaps"):
			r.allowedReads.Add(1)
		default:
			return nil, fmt.Errorf("unexpected request: %s", req.URL.Path)
		}
		body = fmt.Sprintf(`{"apiVersion":%q,"kind":%q,"metadata":{"name":"example","namespace":"default","labels":{"marker":"sensitive-metadata"}},"data":{"marker":"sensitive-data"}}`, apiVersion, kind)
		if !strings.HasSuffix(req.URL.Path, "/example") {
			body = fmt.Sprintf(`{"apiVersion":%q,"kind":%q,"items":[%s]}`, apiVersion, kind+"List", body)
		}
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func TestResourceToolsSecretRestriction(t *testing.T) {
	backend := &resourceTransport{}
	session := newResourceSession(t, backend)
	ctx := context.Background()
	for _, kind := range []string{"Secret", "ConfigMap", "Pod"} {
		for _, tool := range []string{"resource-get", "resource-list"} {
			for _, namespace := range []string{"default", ""} {
				for _, format := range []string{"", "wide", "json", "yaml", "jsonpath={.metadata.name}"} {
					t.Run(kind+"/"+tool+"/"+namespace+"/"+format, func(t *testing.T) {
						args := map[string]any{"version": "v1", "kind": kind, "namespace": namespace, "output_type": format}
						if tool == "resource-get" {
							args["name"] = "example"
						} else {
							args["label_selector"] = "app=test"
							if strings.HasPrefix(format, "jsonpath=") {
								args["output_type"] = "jsonpath={.items[*].metadata.name}"
							}
						}
						result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
						if err != nil {
							t.Fatal(err)
						}
						encoded, err := json.Marshal(result)
						if err != nil {
							t.Fatal(err)
						}
						if kind == "Secret" {
							if !result.IsError || !strings.Contains(string(encoded), "access to Kubernetes Secret resources is not allowed") {
								t.Fatalf("expected Secret denial, got %s", encoded)
							}
							if result.StructuredContent != nil || strings.Contains(string(encoded), "sensitive-") {
								t.Fatalf("Secret data or metadata leaked: %s", encoded)
							}
							if backend.secretReads.Load() != 0 {
								t.Fatal("Secret request reached API transport")
							}
						} else if result.IsError || result.StructuredContent == nil {
							t.Fatalf("allowed resource failed: %s", encoded)
						}
					})
				}
			}
		}
	}
	if backend.allowedReads.Load() == 0 {
		t.Fatal("no allowed reads reached the API transport")
	}
}

func TestResourceToolsSecretResolution(t *testing.T) {
	for _, tt := range []struct {
		name, group, kind string
		wantCustom        bool
	}{
		{name: "nonexistent group", group: "other.example.com", kind: "Secret"},
		{name: "core is not a group alias", group: "core", kind: "Secret"},
		{name: "version is not a group alias", group: "v1", kind: "Secret"},
		{name: "dotted resource", kind: "secrets.v1"},
		{name: "dotted kind", kind: "Secret.v1"},
		{name: "qualified resource", kind: "secrets.v1.core"},
		{name: "qualified custom resource", kind: "secrets.example.com"},
		{name: "custom group with dotted kind", group: "example.com", kind: "secrets.v1"},
		{name: "custom Secret", group: "example.com", kind: "Secret", wantCustom: true},
	} {
		for _, tool := range []string{"resource-get", "resource-list"} {
			t.Run(tt.name+"/"+tool, func(t *testing.T) {
				backend := &resourceTransport{}
				session := newResourceSession(t, backend)
				args := map[string]any{
					"group": tt.group, "version": "v1", "kind": tt.kind,
					"namespace": "default", "output_type": "json",
				}
				if tool == "resource-get" {
					args["name"] = "example"
				}
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				encoded, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				if backend.secretReads.Load() != 0 {
					t.Fatal("request resolved to a core Secret API read")
				}
				if tt.wantCustom {
					if result.IsError || result.StructuredContent == nil || backend.customReads.Load() != 1 {
						t.Fatalf("expected a read from the custom API group, got %s", encoded)
					}
				} else {
					// Exercise the real mapper, not just a recording tool handler.
					if !result.IsError || !strings.Contains(string(encoded), "no matches for kind") {
						t.Fatalf("expected a REST mapping error, got %s", encoded)
					}
					if result.StructuredContent != nil || strings.Contains(string(encoded), "sensitive-") || backend.customReads.Load() != 0 {
						t.Fatalf("unmapped request read resource data: %s", encoded)
					}
				}
			})
		}
	}
}

func newResourceSession(t *testing.T, backend *resourceTransport) *mcp.ClientSession {
	t.Helper()
	clientSet, err := client.NewOVNKMCPServerClientSet(&rest.Config{Host: "https://cluster.example", Transport: backend, QPS: -1})
	if err != nil {
		t.Fatal(err)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	server.AddReceivingMiddleware(secretfilter.BlockSecrets())
	(&MCPServer{clientSet: clientSet}).AddTools(server)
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
	consumer := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	session, err := consumer.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return session
}
