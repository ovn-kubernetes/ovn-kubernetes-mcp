// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package secretfilter

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onsi/gomega"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/types"
)

func TestBlockSecrets(t *testing.T) {
	denied := errSecretAccess.Error()
	for _, tool := range []string{"resource-get", "resource-list", "must-gather-get-resource", "must-gather-list-resources"} {
		t.Run(tool, func(t *testing.T) {
			checkCall(t, tool, `{"kind":"Secret"}`, denied)
			checkCall(t, tool, `{"kind":"Pod","name":"secrets","namespace":"secrets"}`, "")
		})
	}

	for _, tt := range []struct {
		name, tool, args, wantError string
	}{
		{"lowercase", "resource-get", `{"kind":"secret","group":""}`, denied},
		{"plural", "resource-list", `{"kind":"SeCrEtS"}`, denied},
		{"list kind", "resource-list", `{"kind":"SecretList"}`, denied},
		{"whitespace", "resource-get", `{"kind":" secret "}`, denied},
		{"escaped key", "resource-get", `{"k\u0069nd":"Secret"}`, denied},
		{"custom group", "resource-get", `{"kind":"Secret","group":"example.com"}`, ""},
		{"empty suffix", "must-gather-list-resources", `{"kind":"secrets."}`, denied},
		{"core prefix", "must-gather-get-resource", `{"kind":"Secret.co"}`, denied},
		{"core group", "must-gather-list-resources", `{"kind":"secrets.core"}`, denied},
		{"version", "must-gather-list-resources", `{"kind":"secrets.v1"}`, denied},
		{"qualified offline", "must-gather-get-resource", `{"kind":"Secret.v1.core"}`, denied},
		{"offline custom group", "must-gather-list-resources", `{"kind":"secrets.example.com"}`, ""},
		{"offline custom group with core prefix", "must-gather-get-resource", `{"kind":"Secret.core.example.com"}`, ""},
		{"offline ignores group", "must-gather-get-resource", `{"kind":"Secret","group":"example.com"}`, denied},
		{"other kind", "must-gather-list-resources", `{"kind":"ExternalSecret"}`, ""},
		{"other qualified kind", "must-gather-get-resource", `{"kind":"secretstores.external-secrets.io"}`, ""},
		{"missing arguments", "resource-list", "", "JSON object"},
		{"malformed", "resource-get", `{"kind":`, "JSON object"},
		{"null", "resource-get", `null`, "JSON object"},
		{"array", "resource-get", `[]`, "JSON object"},
		{"missing kind", "resource-list", `{}`, "kind must"},
		{"wrong case", "resource-get", `{"Kind":"Secret"}`, "kind must"},
		{"wrong kind case", "resource-list", `{"kind":"Secret","Kind":"Pod"}`, denied},
		{"wrong group case", "resource-list", `{"kind":"Secret","Group":"example.com"}`, denied},
		{"secret last", "resource-list", `{"kind":"Pod","kind":"Secret"}`, denied},
		{"core group last", "resource-list", `{"kind":"Secret","group":"example.com","group":""}`, denied},
		{"null last", "resource-list", `{"kind":"Secret","kind":null}`, "kind must"},
		{"null group", "resource-list", `{"kind":"Secret","group":null}`, "group must"},
		{"blank kind", "resource-list", `{"kind":"  "}`, "kind must"},
		{"invalid kind", "must-gather-list-resources", `{"kind":42}`, "kind must"},
		{"invalid group", "resource-get", `{"kind":"Secret","group":[]}`, "group must"},
		{"unrelated tool", "pod-logs", `{"kind":"Secret"}`, ""},
		{"unrelated arguments", "new-tool", "not json", ""},
	} {
		t.Run(tt.name, func(t *testing.T) { checkCall(t, tt.tool, tt.args, tt.wantError) })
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

func TestSecretFilterMatchesSDKDecoding(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	server.AddReceivingMiddleware(BlockSecrets())
	mcp.AddTool(server, &mcp.Tool{Name: "resource-list"}, func(_ context.Context, _ *mcp.CallToolRequest, in types.ListResourcesParams) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.Group + "/" + in.Kind}}}, nil, nil
	})

	check := gomega.NewWithT(t)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	check.Expect(err).NotTo(gomega.HaveOccurred())
	defer func() { check.Expect(serverSession.Close()).To(gomega.Succeed()) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	check.Expect(err).NotTo(gomega.HaveOccurred())
	defer func() { check.Expect(session.Close()).To(gomega.Succeed()) }()

	for _, tt := range []struct {
		name, fields, wantResource string
	}{
		{"pod last", `"kind":"Secret","kind":"Pod"`, "/Pod"},
		{"custom group last", `"kind":"Secret","group":"","group":"example.com"`, "example.com/Secret"},
		{"conflicting kind", `"kind":"Pod","Kind":"Secret"`, ""},
		{"conflicting group", `"kind":"Secret","group":"example.com","Group":""`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			check := gomega.NewWithT(t)
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
				Name: "resource-list", Arguments: json.RawMessage(`{"version":"v1",` + tt.fields + `}`),
			})
			check.Expect(err).NotTo(gomega.HaveOccurred())
			check.Expect(result.IsError).To(gomega.Equal(tt.wantResource == ""))
			if tt.wantResource != "" {
				check.Expect(result.Content).To(gomega.Equal([]mcp.Content{&mcp.TextContent{Text: tt.wantResource}}))
			}
		})
	}
}

func TestUnrelatedRequests(t *testing.T) {
	for _, method := range []string{"tools/list", "initialize", "ping"} {
		req := &mcp.ListToolsRequest{}
		want := &mcp.ListToolsResult{Tools: []*mcp.Tool{{Name: "resource-get"}}}
		handler := BlockSecrets()(func(_ context.Context, gotMethod string, gotReq mcp.Request) (mcp.Result, error) {
			if gotMethod != method || gotReq != req {
				t.Fatalf("%s: request was changed", method)
			}
			return want, nil
		})
		if got, err := handler(t.Context(), method, req); err != nil || got != want {
			t.Fatalf("%s: request was not passed through: result=%+v, error=%v", method, got, err)
		}
	}
}
