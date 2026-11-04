// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gcpmetadata "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/cloudprovider/gcp/metadata"
)

func TestCloudDiscoveryRetriesAndCancels(t *testing.T) {
	t.Setenv("ENV_CLUSTER_NAME_K8S", "configured")
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = io.WriteString(w, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ipt := newInput()
	require.NoError(t, resolveGCPCloudConfigWithRetry(ctx, ipt, gcpmetadata.NewClientWithHTTP(srv.URL, srv.Client()), time.Millisecond))
	require.NotEmpty(t, ipt.GCPProjectID)
	require.EqualValues(t, 4, calls.Load())
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	require.ErrorIs(t, resolveGCPCloudConfigWithRetry(canceled, newInput(), gcpmetadata.NewClientWithHTTP(srv.URL, srv.Client()), time.Hour), context.Canceled)
	require.EqualValues(t, 4, calls.Load())
}

func TestResolveGCPCloudConfigFromMetadata(t *testing.T) {
	t.Setenv("ENV_CLUSTER_NAME_K8S", "default")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Google", r.Header.Get("Metadata-Flavor"))
		switch r.URL.Path {
		case "/project/project-id":
			_, _ = io.WriteString(w, "project-1")
		case "/instance/attributes/cluster-name":
			_, _ = io.WriteString(w, "cluster-1")
		case "/instance/attributes/cluster-location":
			_, _ = io.WriteString(w, "asia-southeast1")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ipt := newInput()
	err := resolveGCPCloudConfig(context.Background(), ipt, gcpmetadata.NewClientWithHTTP(server.URL, server.Client()))
	require.NoError(t, err)
	assert.Equal(t, "project-1", ipt.GCPProjectID)
	assert.Equal(t, "cluster-1", ipt.GCPClusterName)
	assert.Equal(t, "asia-southeast1", ipt.GCPClusterLocation)
	assert.Equal(t, "cluster-1", getClusterNameK8s())
}

func TestResolveGCPCloudConfigPreservesOverrides(t *testing.T) {
	t.Setenv("ENV_CLUSTER_NAME_K8S", "configured-cluster")

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "metadata should not be requested", http.StatusInternalServerError)
	}))
	defer server.Close()

	ipt := newInput()
	ipt.GCPProjectID = "configured-project"
	ipt.GCPClusterName = "configured-cluster"
	ipt.GCPClusterLocation = "configured-location"

	err := resolveGCPCloudConfig(context.Background(), ipt, gcpmetadata.NewClientWithHTTP(server.URL, server.Client()))
	require.NoError(t, err)
	assert.Zero(t, requests.Load())
	assert.Equal(t, "configured-cluster", getClusterNameK8s())
}

func TestResolveGCPCloudConfigMetadataError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not available", http.StatusNotFound)
	}))
	defer server.Close()

	err := resolveGCPCloudConfig(context.Background(), newInput(), gcpmetadata.NewClientWithHTTP(server.URL, server.Client()))
	require.ErrorContains(t, err, "discover gcp project id")
	require.ErrorContains(t, err, "HTTP 404")
	require.NotContains(t, err.Error(), "not available")
}
