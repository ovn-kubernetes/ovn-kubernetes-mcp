// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes-MCP Contributors
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"net/http"
	"path"
	"strings"

	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/kubectl/pkg/cmd/exec"
)

// OVNKMCPServerClientSet is a client set for the OVN Kubernetes MCP server.
type OVNKMCPServerClientSet struct {
	clientSet                   kubernetes.Interface
	dynamicClient               dynamic.Interface
	deferredDiscoveryRESTMapper *restmapper.DeferredDiscoveryRESTMapper
	config                      *rest.Config
	corev1RestClient            rest.Interface
	podExecutor                 exec.RemoteExecutor
}

// NewOVNKMCPServerClientSet creates Kubernetes clients that reject core Secret API requests.
func NewOVNKMCPServerClientSet(config *rest.Config) (*OVNKMCPServerClientSet, error) {
	// Add the Secret guard without modifying the caller's configuration.
	config = rest.CopyConfig(config)
	serverURL, _, err := rest.DefaultServerUrlFor(config)
	if err != nil {
		return nil, err
	}
	// Match client-go's URL normalization so proxy paths cannot bypass the guard.
	pathPrefix := strings.TrimSuffix(path.Join("/", serverURL.Path), "/")
	config.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return &secretBlockingTransport{next: next, pathPrefix: pathPrefix}
	})

	clientSet := kubernetes.NewForConfigOrDie(config)
	dynamicClient := dynamic.NewForConfigOrDie(config)
	memoryClient := memory.NewMemCacheClient(clientSet.Discovery())
	deferredDiscoveryRESTMapper := restmapper.NewDeferredDiscoveryRESTMapper(memoryClient)
	return &OVNKMCPServerClientSet{
		clientSet:                   clientSet,
		dynamicClient:               dynamicClient,
		deferredDiscoveryRESTMapper: deferredDiscoveryRESTMapper,
		config:                      config,
		corev1RestClient:            clientSet.CoreV1().RESTClient(),
		podExecutor:                 &exec.DefaultRemoteExecutor{},
	}, nil
}
