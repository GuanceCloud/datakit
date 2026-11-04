// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package io

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/constants"
	"github.com/GuanceCloud/pipeline-go/lang"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline/plval"
)

func TestQueueContextCancelsBlockedAdmission(t *testing.T) {
	output := NewDatawayOutput(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fd := GetFeedData()
	fd.cat = point.Logging
	fd.pts = []*point.Point{point.NewPoint("test", nil)}
	fd.syncSend = false
	WithQueueContext(ctx)(fd)
	done := make(chan error, 1)
	go func() { done <- output.Write(fd) }()
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("queue admission ignored cancellation")
	}
	require.Empty(t, output.Reader(point.Logging))
}

func TestQueueContextDoesNotRetractAcceptedPoints(t *testing.T) {
	output := NewDatawayOutput(1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fd := GetFeedData()
	fd.cat = point.Logging
	fd.pts = []*point.Point{point.NewPoint("test", nil)}
	fd.syncSend = false
	WithQueueContext(ctx)(fd)
	require.NoError(t, output.Write(fd))
	cancel()
	accepted := <-output.Reader(point.Logging)
	require.Len(t, accepted.pts, 1)
	require.Equal(t, "test", accepted.pts[0].Name())
	datakit.PutbackPoints(accepted.pts...)
	putFeedData(accepted)
}

type createdPointQueueOutput struct {
	FeederOutputer
	entered chan struct{}
}

func (o *createdPointQueueOutput) Write(fd *feedData) error {
	if fd.cat == point.Metric {
		close(o.entered)
	}
	return o.FeederOutputer.Write(fd)
}

func TestQueueContextCancelsPipelineCreatedPoints(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprintf("drop-%t", drop), func(t *testing.T) {
			previous, _ := plval.GetManager()
			manager := plval.NewScriptManager(nil, nil)
			plval.SetManager(manager)
			t.Cleanup(func() { plval.SetManager(previous) })
			script := `create_point("derived", {}, {"value": 1}, 0, "M")`
			if drop {
				script += "\ndrop()"
			}
			require.NoError(t, manager.LoadScriptWithCatChecked(point.Logging, constants.NSDefault, map[string]string{
				"queue-context.p": script,
			}, nil))
			installTestIO(t, nil)
			output := &createdPointQueueOutput{FeederOutputer: NewDatawayOutput(-1), entered: make(chan struct{})}
			defIO.foDataway = output
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- DefaultFeeder().Feed(point.Logging, []*point.Point{newpt("source", nil, map[string]any{"message": "test"}, time.Now())},
					WithQueueContext(ctx), WithPipelineOption(&lang.LogOption{ScriptMap: map[string]string{"source": "queue-context.p"}}))
			}()
			select {
			case <-output.entered:
			case err := <-done:
				t.Fatalf("Pipeline did not create a point: %v", err)
			case <-time.After(time.Second):
				t.Fatal("Pipeline did not reach output")
			}
			cancel()
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(time.Second):
				// Unblock the old implementation too, so a failing regression cannot leave
				// a writer behind while process-wide IO/manager state is restored.
				t.Error("Pipeline-created point ignored queue cancellation")
				accepted := <-output.Reader(point.Metric)
				datakit.PutbackPoints(accepted.pts...)
				putFeedData(accepted)
				require.ErrorIs(t, <-done, context.Canceled)
			}
		})
	}
}
