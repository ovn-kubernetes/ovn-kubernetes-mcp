// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package secretfilter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var resourceTools = []string{"resource-get", "resource-list", "must-gather-get-resource", "must-gather-list-resources"}

func TestBlockSecrets(t *testing.T) {
	for _, tool := range resourceTools {
		for _, kind := range []string{"Secret", "secret", "secrets", "SeCrEtS", "SecretList", " secret "} {
			for _, format := range []string{"", "wide", "json", "yaml", "jsonpath={.metadata.name}"} {
				for _, namespace := range []string{"default", ""} {
					t.Run(tool+"/"+kind+"/"+format+"/"+namespace, func(t *testing.T) {
						args := fmt.Sprintf(`{"kind":%q,"namespace":%q,"output_type":%q}`, kind, namespace, format)
						checkCall(t, tool, args, errSecretAccess.Error())
					})
				}
			}
		}
	}
}

func TestResourceArguments(t *testing.T) {
	for _, tool := range resourceTools {
		offline := strings.HasPrefix(tool, "must-gather-")
		for _, tt := range []struct {
			name, args, wantError string
		}{
			{"missing arguments", "", "JSON object"},
			{"malformed", `{"kind":`, "JSON object"},
			{"array", `[]`, "JSON object"},
			{"scalar", `"Secret"`, "JSON object"},
			{"null", `null`, "JSON object"},
			{"missing kind", `{}`, "kind must"},
			{"null kind", `{"kind":null}`, "kind must"},
			{"number kind", `{"kind":42}`, "kind must"},
			{"object kind", `{"kind":{}}`, "kind must"},
			{"array kind", `{"kind":[]}`, "kind must"},
			{"boolean kind", `{"kind":false}`, "kind must"},
			{"empty kind", `{"kind":""}`, "kind must"},
			{"blank kind", `{"kind":"  "}`, "kind must"},
			{"wrong case only", `{"Kind":"Secret"}`, "kind must"},
			{"case cannot override secret", `{"kind":"Secret","Kind":"Pod"}`, errSecretAccess.Error()},
			{"case cannot override pod", `{"kind":"Pod","Kind":"Secret"}`, ""},
			{"duplicate secret last", `{"kind":"Pod","kind":"Secret"}`, errSecretAccess.Error()},
			{"duplicate pod last", `{"kind":"Secret","kind":"Pod"}`, ""},
			{"duplicate null last", `{"kind":"Secret","kind":null}`, "kind must"},
			{"escaped key", `{"k\u0069nd":"Secret"}`, errSecretAccess.Error()},
			{"pod named secrets", `{"kind":"Pod","name":"secrets","namespace":"secrets"}`, ""},
			{"configmap", `{"kind":"ConfigMap"}`, ""},
			{"custom kind", `{"kind":"ExternalSecret"}`, ""},
			{"custom qualified kind", `{"kind":"secretstores.external-secrets.io"}`, ""},
			{"other fields left to handler", `{"kind":"Pod","output_type":42}`, ""},
		} {
			t.Run(tool+"/"+tt.name, func(t *testing.T) { checkCall(t, tool, tt.args, tt.wantError) })
		}
		for _, group := range []string{`null`, `42`, `{}`, `[]`, `false`} {
			want := "group must be a string"
			if offline {
				want = errSecretAccess.Error() // Offline tools have no group field.
			}
			t.Run(tool+"/invalid group/"+group, func(t *testing.T) {
				checkCall(t, tool, `{"kind":"Secret","group":`+group+`}`, want)
			})
		}
		for _, args := range []string{
			`{"kind":"Secret","group":""}`,
			`{"kind":"Secret","Group":"example.com"}`,
			`{"kind":"Secret","group":"example.com","group":""}`,
		} {
			t.Run(tool+"/core group/"+args, func(t *testing.T) { checkCall(t, tool, args, errSecretAccess.Error()) })
		}
		for _, args := range []string{
			`{"kind":"Secret","group":"example.com"}`,
			`{"kind":"Secret","group":"","group":"example.com"}`,
			`{"kind":"Secret","group":"example.com","Group":""}`,
			`{"kind":"secrets.v1"}`,
			`{"kind":"Secret.v1.core"}`,
			`{"kind":"secrets.example.com"}`,
		} {
			want := ""
			if offline {
				want = errSecretAccess.Error()
			}
			t.Run(tool+"/non-core or qualified/"+args, func(t *testing.T) { checkCall(t, tool, args, want) })
		}
	}
}

func checkCall(t *testing.T, tool, args, wantError string) {
	t.Helper()
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tool, Arguments: json.RawMessage(args)}}
	ctx := context.Background()
	called := false
	sentinel := &mcp.CallToolResult{}
	handler := BlockSecrets()(func(gotCtx context.Context, method string, gotReq mcp.Request) (mcp.Result, error) {
		called = true
		if gotCtx != ctx || method != "tools/call" || gotReq != req || string(req.Params.Arguments) != args {
			t.Fatal("middleware changed the request")
		}
		return sentinel, context.DeadlineExceeded
	})
	result, err := handler(ctx, "tools/call", req)
	if wantError == "" {
		if !called || result != sentinel || err != context.DeadlineExceeded {
			t.Fatalf("request/result/error not passed through: called=%v, result=%+v, error=%v", called, result, err)
		}
		return
	}
	if called || err != nil {
		t.Fatalf("denied request invoked next=%v or returned protocol error=%v", called, err)
	}
	toolResult, ok := result.(*mcp.CallToolResult)
	if !ok || !toolResult.IsError || toolResult.StructuredContent != nil || len(toolResult.Content) != 1 {
		t.Fatalf("expected tool error without structured content, got %+v", result)
	}
	message, ok := toolResult.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(message.Text, wantError) {
		t.Fatalf("expected %q, got %+v", wantError, toolResult.Content)
	}
}

func TestUnrelatedRequests(t *testing.T) {
	checkCall(t, "pod-logs", `{"kind":"Secret"}`, "")
	checkCall(t, "new-tool", `not json`, "")
	for _, method := range []string{"tools/list", "initialize", "ping", "tools/call"} {
		t.Run(method, func(t *testing.T) {
			for _, req := range []mcp.Request{nil, &mcp.ListToolsRequest{}, &mcp.CallToolRequest{}} {
				called := false
				sentinel := &mcp.ListToolsResult{Tools: []*mcp.Tool{{Name: "resource-get"}}}
				handler := BlockSecrets()(func(_ context.Context, gotMethod string, gotReq mcp.Request) (mcp.Result, error) {
					called = true
					if gotMethod != method || gotReq != req {
						t.Fatal("request was changed")
					}
					return sentinel, nil
				})
				result, err := handler(context.Background(), method, req)
				if !called || err != nil || result != sentinel {
					t.Fatalf("request was not passed through: result=%+v, error=%v", result, err)
				}
			}
		})
	}
}
