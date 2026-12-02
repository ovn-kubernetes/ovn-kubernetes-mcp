// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ovn-kubernetes/ovn-kubernetes-mcp/pkg/utils"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/client-go/rest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSecretTransportPreservesTLSConfig(t *testing.T) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	transport := &secretBlockingTransport{next: &http.Transport{TLSClientConfig: tlsConfig}}
	got, err := utilnet.TLSClientConfig(transport)
	if err != nil || got != tlsConfig {
		t.Fatalf("TLS config was hidden by wrapper: %v, %v", got, err)
	}
}

func TestSecretBlockingTransport(t *testing.T) {
	tests := []struct {
		path    string
		blocked bool
	}{
		{"/api/v1/secrets", true},
		{"/api/v1/secrets?labelSelector=app%3Dtest", true},
		{"/api/v1/namespaces/default/secrets", true},
		{"/api/v1/namespaces/default/secrets/example", true},
		{"/api/v1/namespaces/default/secrets/example/status", true},
		{"/api/v1/namespaces/default/secrets?watch=true", true},
		{"/api/v1/watch/secrets", true},
		{"/api/v1/watch/namespaces/default/secrets", true},
		{"/api/v1/namespaces/default/%73ecrets/example", true},
		{"/api", false},
		{"/api/v1", false},
		{"/api/v1/", false},
		{"/apis", false},
		{"/api/v1/namespaces", false},
		{"/api/v1/namespaces/secrets", false},
		{"/api/v1/namespaces/secrets/status", false},
		{"/api/v1/namespaces/secrets/pods", false},
		{"/api/v1/namespaces/default/configmaps/secrets", false},
		{"/api/v1/namespaces/default/pods/example/log", false},
		{"/api/v1/nodes/secrets", false},
		{"/apis/example.com/v1/namespaces/default/secrets", false},
		{"/apis/apps/v1/namespaces/default/deployments", false},
	}
	for _, prefix := range []string{"", "/k8s/clusters/example"} {
		for _, tt := range tests {
			t.Run(prefix+tt.path, func(t *testing.T) {
				forwarded := false
				response := &http.Response{StatusCode: http.StatusOK}
				transport := &secretBlockingTransport{
					pathPrefix: prefix,
					next: roundTripFunc(func(*http.Request) (*http.Response, error) {
						forwarded = true
						return response, nil
					}),
				}
				req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://cluster.example"+prefix+tt.path, nil)
				if err != nil {
					t.Fatal(err)
				}
				// Requesting only metadata must not bypass the Secret restriction.
				req.Header.Set("Accept", "application/json;as=PartialObjectMetadata;g=meta.k8s.io;v=v1")
				got, err := transport.RoundTrip(req)
				if tt.blocked {
					if !errors.Is(err, utils.ErrSecretAccess) || got != nil || forwarded {
						t.Fatalf("Secret request: response=%v error=%v forwarded=%v", got, err, forwarded)
					}
				} else if err != nil || got != response || !forwarded {
					t.Fatalf("allowed request: response=%v error=%v forwarded=%v", got, err, forwarded)
				}
			})
		}
	}
}

func TestClientSecretRestriction(t *testing.T) {
	for _, prefix := range []string{"", "/k8s/clusters/example/", "/k8s//clusters/../clusters/example/"} {
		t.Run(prefix, func(t *testing.T) {
			forwarded := 0
			wrapped := 0
			config := &rest.Config{
				Host: "https://cluster.example" + prefix,
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					forwarded++
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"example"}}`)),
						Request:    req,
					}, nil
				}),
				WrapTransport: func(next http.RoundTripper) http.RoundTripper {
					return roundTripFunc(func(req *http.Request) (*http.Response, error) {
						wrapped++
						return next.RoundTrip(req)
					})
				},
			}
			client, err := NewOVNKMCPServerClientSet(config)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			checks := map[string]func() error{
				"typed get": func() error {
					_, err := client.clientSet.CoreV1().Secrets("default").Get(ctx, "example", metav1.GetOptions{})
					return err
				},
				"typed list all namespaces": func() error {
					_, err := client.clientSet.CoreV1().Secrets("").List(ctx, metav1.ListOptions{})
					return err
				},
				"typed watch": func() error {
					watcher, err := client.clientSet.CoreV1().Secrets("default").Watch(ctx, metav1.ListOptions{})
					if watcher != nil {
						watcher.Stop()
					}
					return err
				},
				"dynamic get": func() error {
					_, err := client.getResource(ctx, schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, "example", "default")
					return err
				},
				"dynamic list": func() error {
					_, err := client.listResources(ctx, schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, "", "app=test")
					return err
				},
				"raw REST": func() error {
					return client.corev1RestClient.Get().Namespace("default").Resource("secrets").Name("example").Do(ctx).Error()
				},
			}
			for name, check := range checks {
				t.Run(name, func(t *testing.T) {
					if err := check(); !errors.Is(err, utils.ErrSecretAccess) {
						t.Fatalf("expected Secret denial, got %v", err)
					}
				})
			}
			if forwarded != 0 || wrapped != 0 {
				t.Fatalf("Secret requests reached underlying transport: %d/%d", forwarded, wrapped)
			}
			if _, err := client.clientSet.CoreV1().ConfigMaps("default").Get(ctx, "example", metav1.GetOptions{}); err != nil {
				t.Fatal(err)
			}
			if forwarded != 1 || wrapped != 1 {
				t.Fatalf("allowed request did not preserve existing wrapper: %d/%d", forwarded, wrapped)
			}
			// Verify that the caller's original config remains unrestricted.
			original, err := rest.HTTPClientFor(config)
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(config.Host, "/")+"/api/v1/secrets", nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := original.Do(req)
			if err != nil {
				t.Fatalf("original config was modified: %v", err)
			}
			if err := response.Body.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
