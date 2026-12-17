// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"os"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onsi/gomega"
	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/kubernetes/types"
)

func TestAllowSecrets(t *testing.T) {
	for _, tt := range []struct {
		name     string
		flags    []string
		allowed  bool
		disabled bool
	}{
		{name: "default"},
		{name: "explicit false", flags: []string{"--allow-secrets=false"}},
		{name: "opt out", flags: []string{"--allow-secrets"}, allowed: true},
		{name: "disabled tool", flags: []string{"--disable-tools=resource-list"}, disabled: true},
		{name: "opt out with disabled tool", flags: []string{"--allow-secrets", "--disable-tools=resource-list"}, disabled: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			originalFlags, originalArgs := flag.CommandLine, os.Args
			t.Cleanup(func() { flag.CommandLine, os.Args = originalFlags, originalArgs })
			flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
			os.Args = append([]string{"test"}, tt.flags...)

			server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
			addMiddleware(parseFlags(), server)
			var called atomic.Bool
			mcp.AddTool(server, &mcp.Tool{Name: "resource-list"}, func(context.Context, *mcp.CallToolRequest, types.ListResourcesParams) (*mcp.CallToolResult, any, error) {
				called.Store(true)
				return &mcp.CallToolResult{}, nil, nil
			})

			check := gomega.NewWithT(t)
			ctx := t.Context()
			serverTransport, clientTransport := mcp.NewInMemoryTransports()
			serverSession, err := server.Connect(ctx, serverTransport, nil)
			check.Expect(err).NotTo(gomega.HaveOccurred())
			defer func() { check.Expect(serverSession.Close()).To(gomega.Succeed()) }()

			client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
			session, err := client.Connect(ctx, clientTransport, nil)
			check.Expect(err).NotTo(gomega.HaveOccurred())
			defer func() { check.Expect(session.Close()).To(gomega.Succeed()) }()

			listed, err := session.ListTools(ctx, nil)
			check.Expect(err).NotTo(gomega.HaveOccurred())

			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name:      "resource-list",
				Arguments: map[string]string{"kind": "Secret", "version": "v1"},
			})
			check.Expect(called.Load()).To(gomega.Equal(tt.allowed))
			if tt.disabled {
				check.Expect(listed.Tools).To(gomega.BeEmpty())
				check.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("disabled by server configuration")))
				return
			}
			check.Expect(listed.Tools).To(gomega.HaveLen(1))
			check.Expect(err).NotTo(gomega.HaveOccurred())
			check.Expect(result.IsError).To(gomega.Equal(!tt.allowed))
		})
	}
}
