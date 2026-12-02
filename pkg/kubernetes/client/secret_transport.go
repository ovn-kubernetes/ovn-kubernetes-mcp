// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"net/http"
	"strings"

	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/utils"
)

// secretBlockingTransport blocks core v1 Secret API requests, including metadata-only reads.
type secretBlockingTransport struct {
	next       http.RoundTripper
	pathPrefix string // Normalized proxy path from config.Host, if any.
}

// WrappedRoundTripper lets client-go inspect TLS settings and clean up connections.
func (t *secretBlockingTransport) WrappedRoundTripper() http.RoundTripper {
	return t.next
}

func (t *secretBlockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if apiPath, ok := strings.CutPrefix(req.URL.Path, t.pathPrefix+"/api/v1/"); ok {
		// Support legacy watch paths as well as query-based watches.
		apiPath = strings.TrimPrefix(apiPath, "watch/")
		parts := strings.SplitN(apiPath, "/", 4)
		// Match secrets[/name] or namespaces/<namespace>/secrets[/name].
		if parts[0] == "secrets" ||
			(len(parts) >= 3 && parts[0] == "namespaces" && parts[2] == "secrets") {
			return nil, utils.ErrSecretAccess
		}
	}
	return t.next.RoundTrip(req)
}
