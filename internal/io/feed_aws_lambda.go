// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2024-present Guance, Inc.

package io

import (
	"context"
	"time"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

type awsLambdaOutput struct {
	cache map[point.Category]*SafeSlice[[]*point.Point, *point.Point]
}

func (a *awsLambdaOutput) Write(fo *feedData) error {
	if fo.syncSend {
		defer a.flush()
	}
	if len(fo.pts) == 0 {
		return nil
	}
	a.cache[fo.cat].Append(fo.pts)

	return nil
}

func (a *awsLambdaOutput) WriteLastError(err string, opts ...metrics.LastErrorOption) {
	writeLastError(err, opts...)
}

func (a *awsLambdaOutput) Reader(_ point.Category) <-chan *feedData {
	panic("unsupported")
}

func (a *awsLambdaOutput) flush() {
	// Lambda has no WAL copy. Allow the in-flight/final flush to finish after
	// Exit, with one shared budget for all categories, batches and retries.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exit := datakit.Exit.Wait()
	go func() {
		select {
		case <-exit:
		case <-ctx.Done():
			return
		}
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-ctx.Done():
		}
	}()

	for i := 0; i < 2; i++ {
		for cat, arr := range a.cache {
			pts := arr.Reset(true)
			if len(pts) == 0 {
				continue
			}
			err := defIO.compactAndUpload(ctx, pts, cat)
			if err != nil {
				log.Warnf("post %d points to %s failed: %s, ignored", len(pts), cat, err)
			}
			datakit.PutbackPoints(pts...)
		}
	}
}

func NewAwsLambdaOutput() *awsLambdaOutput {
	fo := &awsLambdaOutput{
		cache: map[point.Category]*SafeSlice[[]*point.Point, *point.Point]{},
	}
	for _, category := range point.AllCategories() {
		if category == point.Metric || category == point.Logging || category == point.Tracing {
			fo.cache[category] = NewSafeSlice[[]*point.Point](256)
			continue
		}
		fo.cache[category] = NewSafeSlice[[]*point.Point](0)
	}
	g := goroutine.G("io/aws_lambda_output")
	g.Go(func(ctx context.Context) error {
		defer fo.flush()
		for {
			fo.flush()
			select {
			case <-ctx.Done():
				return nil
			case <-datakit.Exit.Wait():
				return nil
			default:
				time.Sleep(time.Second)
			}
		}
	})
	return fo
}
