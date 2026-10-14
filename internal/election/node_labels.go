// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package election

import (
	"context"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

const nodeLabelRetryMaxInterval = 30 * time.Second

func (x *leaderElection) waitForNodeLabels(stop <-chan interface{}) bool {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	defer func() {
		cancel()
		<-done
	}()

	return x.checkNodeLabels(ctx)
}

func (x *leaderElection) checkNodeLabels(ctx context.Context) bool {
	x.status = StatusBanned
	x.reportStatus(x.status.String())
	retryInterval := time.Second
	for {
		if ctx.Err() != nil {
			return false
		}
		allowed, err := x.nodeLabelChecker(ctx)
		if ctx.Err() != nil {
			return false
		}
		if err == nil {
			if !allowed {
				log.Info("node labels do not match election selector; banned until restart")
				return false
			}
			// Once labels are known, keep the admission decision for this process.
			electionStatusVec.DeleteLabelValues(CurrentElected, x.id, x.namespace, StatusBanned.String())
			x.status = StatusFail
			log.Info("node labels match election selector; allowed to participate")
			return true
		}

		log.Warnf("cannot check election node labels: %s; keeping inputs paused, retrying in %s", err, retryInterval)
		if err := datakit.SleepContext(ctx, retryInterval); err != nil {
			return false
		}
		retryInterval = min(retryInterval*2, nodeLabelRetryMaxInterval)
	}
}
