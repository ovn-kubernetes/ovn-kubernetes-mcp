// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package secretfilter

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	k8stypes "github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/types"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/middleware/timeout"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/middleware/toolfilter"
	mustgathertypes "github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/must-gather/types"
)

func TestSDKArgumentDecoding(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	server.AddReceivingMiddleware(BlockSecrets())
	var calls atomic.Int32
	addRecordingTool[k8stypes.GetResourceParams](server, "resource-get", &calls)
	addRecordingTool[k8stypes.ListResourcesParams](server, "resource-list", &calls)
	addRecordingTool[mustgathertypes.GetResourceParams](server, "must-gather-get-resource", &calls)
	addRecordingTool[mustgathertypes.ListResourcesParams](server, "must-gather-list-resources", &calls)
	session := connectClient(t, server)
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil || len(listed.Tools) != len(resourceTools) {
		t.Fatalf("resource tools must remain discoverable: tools=%+v, error=%v", listed, err)
	}
	for _, tool := range resourceTools {
		offline := strings.HasPrefix(tool, "must-gather-")
		for _, tt := range []struct {
			name, fields, wantKind, wantGroup, wantError string
		}{
			{"ordinary pod", `"kind":"Pod"`, "Pod", "", ""},
			{"ordinary secret", `"kind":"Secret"`, "", "", errSecretAccess.Error()},
			{"wrong case", `"Kind":"Secret"`, "", "", "kind must"},
			{"case cannot override pod", `"kind":"Pod","Kind":"Secret"`, "", "", "unexpected additional properties"},
			{"case cannot override secret", `"kind":"Secret","Kind":"Pod"`, "", "", errSecretAccess.Error()},
			{"pod last", `"kind":"Secret","kind":"Pod"`, "Pod", "", ""},
			{"secret last", `"kind":"Pod","kind":"Secret"`, "", "", errSecretAccess.Error()},
			{"null last", `"kind":"Secret","kind":null`, "", "", "kind must"},
			{"pod after null", `"kind":null,"kind":"Pod"`, "Pod", "", ""},
			{"null kind", `"kind":null`, "", "", "kind must"},
			{"invalid kind", `"kind":[]`, "", "", "kind must"},
			{"escaped key", `"k\u0069nd":"Secret"`, "", "", errSecretAccess.Error()},
			{"wrong group case", `"kind":"Secret","Group":"example.com"`, "", "", errSecretAccess.Error()},
			{"core group last", `"kind":"Secret","group":"example.com","group":""`, "", "", errSecretAccess.Error()},
			{"custom group", `"kind":"Secret","group":"example.com"`, "Secret", "example.com", ""},
			{"custom group last", `"kind":"Secret","group":"","group":"example.com"`, "Secret", "example.com", ""},
			{"custom group casing", `"kind":"Secret","group":"example.com","Group":""`, "Secret", "example.com", "unexpected additional properties"},
			{"null group", `"kind":"Secret","group":null`, "", "", "group must"},
			{"qualified secret", `"kind":"secrets.v1"`, "secrets.v1", "", ""},
		} {
			t.Run(tool+"/"+tt.name, func(t *testing.T) {
				wantError := tt.wantError
				if offline && (tt.wantKind == "Secret" || tt.wantKind == "secrets.v1" || tt.name == "null group") {
					wantError = errSecretAccess.Error()
				}
				fields := `"namespace":"secrets",`
				if offline {
					fields += `"must_gather_path":"/archive",`
				} else {
					fields += `"version":"v1",`
				}
				if tool == "resource-get" || tool == "must-gather-get-resource" {
					fields += `"name":"secrets",`
				}
				args := json.RawMessage(`{` + fields + tt.fields + `}`)
				before := calls.Load()
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
				if err != nil {
					t.Fatalf("expected a tool result, got protocol error: %v", err)
				}
				if len(result.Content) != 1 {
					t.Fatalf("unexpected content: %+v", result)
				}
				text, ok := result.Content[0].(*mcp.TextContent)
				if !ok {
					t.Fatalf("unexpected content type: %T", result.Content[0])
				}
				if wantError != "" {
					if !result.IsError || result.StructuredContent != nil || !strings.Contains(text.Text, wantError) || calls.Load() != before {
						t.Fatalf("expected denial before handler, got %+v (handler calls=%d)", result, calls.Load()-before)
					}
					return
				}
				if result.IsError || calls.Load() != before+1 {
					t.Fatalf("expected handler success, got %+v: %s", result, text.Text)
				}
				var decoded map[string]any
				if err := json.Unmarshal([]byte(text.Text), &decoded); err != nil {
					t.Fatal(err)
				}
				if decoded["kind"] != tt.wantKind {
					t.Fatalf("SDK decoded kind=%v, want %q", decoded["kind"], tt.wantKind)
				}
				if group, _ := decoded["group"].(string); group != tt.wantGroup {
					t.Fatalf("SDK decoded group=%q, want %q", group, tt.wantGroup)
				}
			})
		}
	}
}

func TestDisabledToolPrecedence(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	// Match main: the last registered middleware runs first.
	server.AddReceivingMiddleware(BlockSecrets())
	server.AddReceivingMiddleware(timeout.ToolTimeout(time.Second))
	server.AddReceivingMiddleware(toolfilter.ToolFilter(map[string]bool{"resource-get": true}))
	var calls atomic.Int32
	addRecordingTool[k8stypes.GetResourceParams](server, "resource-get", &calls)
	addRecordingTool[k8stypes.ListResourcesParams](server, "resource-list", &calls)
	session := connectClient(t, server)
	_, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "resource-get", Arguments: map[string]any{"kind": "Secret"}})
	if err == nil || !strings.Contains(err.Error(), "disabled by server configuration") || calls.Load() != 0 {
		t.Fatalf("expected disabled-tool error before Secret check: error=%v, calls=%d", err, calls.Load())
	}
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil || len(listed.Tools) != 1 || listed.Tools[0].Name != "resource-list" {
		t.Fatalf("unexpected visible tools: %+v, error=%v", listed, err)
	}
}

// Use the production input types so SDK schema validation and decoding are exercised.
func addRecordingTool[In any](server *mcp.Server, name string, calls *atomic.Int32) {
	mcp.AddTool(server, &mcp.Tool{Name: name}, func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		calls.Add(1)
		encoded, err := json.Marshal(in)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}}, nil, nil
	})
}

func connectClient(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := serverSession.Close(); err != nil {
			t.Error(err)
		}
	})
	consumer := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	session, err := consumer.Connect(context.Background(), clientTransport, nil)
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
