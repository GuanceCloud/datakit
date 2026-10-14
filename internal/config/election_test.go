// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package config

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func TestElectionNodeLabelSelectorConfig(t *testing.T) {
	t.Setenv("ENV_ENABLE_ELECTION", "")
	t.Setenv("ENV_ELECTION_NODE_LABEL_SELECTOR", "pool in (a,b),db-access=true")
	c := DefaultConfig()
	c.loadElectionEnvs()
	require.False(t, c.Election.Enable, "selector must not enable election")
	require.Equal(t, "pool in (a,b),db-access=true", c.Election.NodeLabelSelector)

	_, err := toml.Decode("[election]\nenable = true\nnode_label_selector = 'pool=c'", c)
	require.NoError(t, err)
	require.Equal(t, "pool=c", c.Election.NodeLabelSelector)
	c.loadElectionEnvs()
	require.True(t, c.Election.Enable)
	require.Equal(t, "pool in (a,b),db-access=true", c.Election.NodeLabelSelector)
}

func TestElectionNodeLabelCheckerActivation(t *testing.T) {
	for _, tc := range []struct {
		name, port, selector     string
		enabled, active, invalid bool
	}{
		{name: "non-kubernetes ignores selector", selector: "pool=a", enabled: true},
		{name: "non-kubernetes ignores invalid selector", selector: "pool in (", enabled: true},
		{name: "disabled election", port: "443", selector: "pool in ("},
		{name: "empty selector", port: "443", enabled: true},
		{name: "blank selector", port: "443", selector: "  ", enabled: true},
		{name: "kubernetes", port: "443", selector: "pool=a", enabled: true, active: true},
		{name: "invalid selector", port: "443", selector: "pool in (", enabled: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KUBERNETES_SERVICE_PORT", tc.port)
			c := DefaultConfig()
			c.Election.Enable = tc.enabled
			c.Election.NodeLabelSelector = tc.selector
			check, err := c.electionNodeLabelChecker(func() (kubernetesNodeLabelGetter, error) {
				t.Fatal("building a checker must not contact Kubernetes")
				return nil, nil
			})
			if tc.invalid {
				require.ErrorContains(t, err, "node_label_selector")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.active, check != nil)
		})
	}
}

func TestElectionNodeLabelCheckerMatchesRawLabels(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	t.Setenv("ENV_K8S_NODE_NAME", "actual-node")
	t.Setenv("ENV_K8S_CLUSTER_NODE_NAME", "cluster_actual-node")
	t.Setenv("ENV_HOSTNAME", "custom-host")
	originalDocker := datakit.Docker
	datakit.Docker = false
	t.Cleanup(func() { datakit.Docker = originalDocker })

	for _, tc := range []struct {
		name, selector string
		labels         map[string]string
		want           bool
	}{
		{"all requirements match", "example.com/pool in (a,b),db-access=true", map[string]string{"example.com/pool": "b", "db-access": "true"}, true},
		{"one requirement fails", "pool=a,db-access=true", map[string]string{"pool": "a", "db-access": "false"}, false},
		{"missing required label", "db-access=true", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultConfig()
			c.Election.Enable = true
			c.Election.NodeLabelSelector = tc.selector
			check, err := c.electionNodeLabelChecker(func() (kubernetesNodeLabelGetter, error) {
				return func(ctx context.Context, nodeName string) (map[string]string, error) {
					require.Equal(t, "actual-node", nodeName)
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.LessOrEqual(t, time.Until(deadline), kubernetesNodeLabelResolveTimeout)
					return tc.labels, nil
				}, nil
			})
			require.NoError(t, err)
			allowed, err := check(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, allowed)
		})
	}
}

func TestElectionNodeLabelCheckerRetriesUnknownLabels(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	t.Setenv("ENV_K8S_NODE_NAME", "node-a")
	c := DefaultConfig()
	c.Election.Enable = true
	c.Election.NodeLabelSelector = "!disabled"
	initCalls, getCalls := 0, 0
	check, err := c.electionNodeLabelChecker(func() (kubernetesNodeLabelGetter, error) {
		initCalls++
		if initCalls == 1 {
			return nil, errors.New("service account unavailable")
		}
		return func(context.Context, string) (map[string]string, error) {
			getCalls++
			if getCalls == 1 {
				return nil, errors.New("forbidden")
			}
			return nil, nil
		}, nil
	})
	require.NoError(t, err)
	for range 2 {
		allowed, err := check(context.Background())
		require.Error(t, err)
		require.False(t, allowed, "unknown labels must not match a negative selector")
	}
	allowed, err := check(context.Background())
	require.NoError(t, err)
	require.True(t, allowed)
	require.Equal(t, 2, initCalls, "reuse the successfully initialized client")
	require.Equal(t, 2, getCalls)
}

func TestElectionNodeLabelCheckerMissingNodeName(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	t.Setenv("ENV_K8S_NODE_NAME", "")
	t.Setenv("NODE_NAME", "")
	t.Setenv("ENV_HOSTNAME", "not-a-node-name")
	c := DefaultConfig()
	c.Election.Enable = true
	c.Election.NodeLabelSelector = "!disabled"
	check, err := c.electionNodeLabelChecker(func() (kubernetesNodeLabelGetter, error) {
		t.Fatal("must not request an unknown Node")
		return nil, nil
	})
	require.NoError(t, err)
	allowed, err := check(context.Background())
	require.ErrorContains(t, err, "ENV_K8S_NODE_NAME")
	require.False(t, allowed)
}
