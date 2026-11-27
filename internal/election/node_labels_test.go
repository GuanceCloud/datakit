// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package election

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type admissionInput struct {
	inputs.Input
	lifecycleInput
}

func TestElectionStartPausesBeforeAdmission(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		enabled                bool
		whitelist              []string
		wantChecks, wantPauses int
	}{
		{name: "disabled"},
		{name: "name banned", enabled: true, whitelist: []string{"another-node"}, wantPauses: 1},
		{name: "selector only", enabled: true, wantChecks: 1, wantPauses: 1},
		{name: "name allowed but labels banned", enabled: true, whitelist: []string{"node-a"}, wantChecks: 1, wantPauses: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plugin := &admissionInput{}
			original := inputs.AllInputsInfo
			inputs.AllInputsInfo = map[string][]*inputs.InputInfo{"test": {{Input: plugin}}}
			t.Cleanup(func() { inputs.AllInputsInfo = original })
			calls := 0
			instance := prepareElection(WithElectionEnabled(tc.enabled), WithID("node-a"), WithNamespace(t.Name()),
				WithElectionWhitelist(tc.whitelist),
				WithNodeLabelChecker(func(context.Context) (bool, error) {
					calls++
					require.Equal(t, 1, plugin.pauseCalls)
					return false, nil
				}))
			require.Equal(t, tc.wantPauses, plugin.pauseCalls, "pause before Start returns")
			if instance != nil && instance.status != StatusBanned {
				instance.Run()
			}
			require.Equal(t, tc.wantChecks, calls)
			require.Zero(t, plugin.resumeCalls)
		})
	}
}

func TestElectionNodeLabelsRetryBeforeCampaign(t *testing.T) {
	preserveCurrentElected(t)
	plugin := &lifecycleInput{}
	calls := 0
	x := newLeaderElection(&option{
		id: "node-a", namespace: t.Name(),
		puller: &datawayRegressionPuller{campaignBody: []byte(`{"content":{"status":"success","incumbency_id":"node-a","interval":4}}`)},
		nodeLabelChecker: func(context.Context) (bool, error) {
			calls++
			require.Equal(t, 1, plugin.pauseCalls)
			require.Zero(t, plugin.resumeCalls)
			if calls == 1 {
				return false, errors.New("node labels unavailable")
			}
			return true, nil
		},
	}, []inputs.ElectionInput{plugin})
	x.setPluginsRunning(false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.True(t, x.checkNodeLabels(ctx))
	require.Equal(t, StatusFail, x.status)
	require.Zero(t, plugin.resumeCalls, "passing admission is not winning election")
	_, err := x.runOnce()
	require.NoError(t, err)
	require.Equal(t, StatusSuccess, x.status)
	require.Equal(t, 1, plugin.resumeCalls)
	require.Equal(t, 2, calls, "campaign must not re-read labels")
}

func TestElectionNodeLabelsCancellation(t *testing.T) {
	for _, inFlight := range []bool{false, true} {
		t.Run(map[bool]string{false: "during backoff", true: "during request"}[inFlight], func(t *testing.T) {
			started := make(chan struct{})
			exit := cliutils.NewSem()
			x := newLeaderElection(&option{
				id: "node-a", namespace: t.Name(),
				nodeLabelChecker: func(ctx context.Context) (bool, error) {
					close(started)
					if inFlight {
						<-ctx.Done()
						return false, ctx.Err()
					}
					return false, errors.New("unavailable")
				},
			}, nil)
			done := make(chan bool, 1)
			go func() { done <- x.waitForNodeLabels(exit.Wait()) }()
			t.Cleanup(exit.Close)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("label check did not start")
			}
			exit.Close()
			select {
			case allowed := <-done:
				require.False(t, allowed)
				require.Equal(t, StatusBanned, x.status)
			case <-time.After(time.Second):
				t.Fatal("label check did not stop promptly")
			}
		})
	}
}
