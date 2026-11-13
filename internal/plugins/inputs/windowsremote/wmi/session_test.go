// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package wmi

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionInitializationFailureCleansUp(t *testing.T) {
	want := errors.New("authentication failed")
	var cleaned atomic.Bool
	service, err := startServices(context.Background(), func(context.Context) (queryFunc, func(), error) {
		return nil, func() { cleaned.Store(true) }, want
	})
	require.ErrorIs(t, err, want)
	require.Nil(t, service)
	require.True(t, cleaned.Load())
}

func TestSessionCancellationDoesNotModifyDestination(t *testing.T) {
	type row struct{ Value int }
	entered, release := make(chan struct{}), make(chan struct{})
	service, err := startServices(context.Background(), func(context.Context) (queryFunc, func(), error) {
		return func(ctx context.Context, _ string, dst interface{}) error {
			close(entered)
			<-ctx.Done()
			<-release
			*dst.(*[]row) = []row{{Value: 99}}
			return nil
		}, nil, nil
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	dst := []row{{Value: 7}}
	result := make(chan error, 1)
	go func() { result <- service.QueryContext(ctx, "query", &dst) }()
	<-entered
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	// This write would race with a worker that kept the caller's destination.
	dst[0].Value = 8
	close(release)
	require.NoError(t, service.Close())
	require.Equal(t, []row{{Value: 8}}, dst)
}

func TestSessionConcurrentCloseCancelsPendingQueries(t *testing.T) {
	entered := make(chan struct{})
	var cleaned atomic.Int32
	service, err := startServices(context.Background(), func(context.Context) (queryFunc, func(), error) {
		return func(ctx context.Context, _ string, _ interface{}) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}, func() { cleaned.Add(1) }, nil
	})
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() { var dst []struct{ Value int }; result <- service.Query("query", &dst) }()
	<-entered
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _ = service.Close() })
	}
	wg.Wait()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("query did not stop")
	}
	require.EqualValues(t, 1, cleaned.Load())
	var dst []struct{ Value int }
	require.ErrorIs(t, service.Query("query", &dst), context.Canceled)
}

func TestSessionTimeoutWaitsForDelayedCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type row struct{ Value int }
		releaseCall, releaseCleanup := make(chan struct{}), make(chan struct{})
		finishCall := sync.OnceFunc(func() { close(releaseCall) })
		finishCleanup := sync.OnceFunc(func() { close(releaseCleanup) })
		defer finishCall()
		defer finishCleanup()
		cleaned := 0
		service, err := startServices(context.Background(), func(context.Context) (queryFunc, func(), error) {
			return func(_ context.Context, _ string, dst interface{}) error {
				// Model a native call that returns only after cancellation has reached its caller.
				<-releaseCall
				*dst.(*[]row) = []row{{Value: 99}}
				return nil
			}, func() { <-releaseCleanup; cleaned++ }, nil
		})
		require.NoError(t, err)
		dst := []row{{Value: 7}}
		result := make(chan error, 1)
		go func() { result <- service.Query("query", &dst) }()
		synctest.Wait()
		time.Sleep(queryTimeout) // Advance virtual time, without waiting 30 real seconds.
		require.ErrorIs(t, <-result, context.DeadlineExceeded)
		dst[0].Value = 8

		closed := make(chan error, 8)
		for range cap(closed) {
			go func() { closed <- service.Close() }()
		}
		synctest.Wait()
		require.Empty(t, closed, "Close must wait for the native call")
		finishCall()
		synctest.Wait()
		require.Empty(t, closed, "Close must also wait for resource cleanup")
		finishCleanup()
		for range cap(closed) {
			require.NoError(t, <-closed)
		}
		require.Equal(t, 1, cleaned)
		require.Equal(t, []row{{Value: 8}}, dst)
	})
}

func TestSessionCancellationDuringInitialization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		cleaned := false
		var service *SWbemServices
		result := make(chan error, 1)
		go func() {
			var err error
			service, err = startServices(ctx, func(ctx context.Context) (queryFunc, func(), error) {
				<-ctx.Done()
				<-release
				return nil, func() { cleaned = true }, ctx.Err()
			})
			result <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		require.Empty(t, result, "initialization must finish cleanup before returning")
		finish()
		require.ErrorIs(t, <-result, context.Canceled)
		require.Nil(t, service)
		require.True(t, cleaned)
	})
}

func TestSessionReopenAfterQueryFailure(t *testing.T) {
	want := errors.New("RPC unavailable")
	cleaned := 0
	for i := range 50 {
		service, err := startServices(context.Background(), func(context.Context) (queryFunc, func(), error) {
			return func(_ context.Context, _ string, dst interface{}) error {
				if i%2 == 0 {
					return want
				}
				*dst.(*[]struct{ Value int }) = []struct{ Value int }{{Value: 42}}
				return nil
			}, func() { cleaned++ }, nil
		})
		require.NoError(t, err)
		var dst []struct{ Value int }
		err = service.Query("query", &dst)
		require.NoError(t, service.Close())
		require.NoError(t, service.Close())
		if i%2 == 0 {
			require.ErrorIs(t, err, want)
			require.Empty(t, dst)
		} else {
			require.NoError(t, err)
			require.Equal(t, []struct{ Value int }{{Value: 42}}, dst)
		}
		require.Equal(t, i+1, cleaned)
	}
}

// Measure the public query path with an in-memory backend, excluding COM/RPC latency.
func BenchmarkWMIQueryParallel(b *testing.B) {
	type row struct{ Value uint64 }
	rows := make([]row, 32)
	service, err := startServices(context.Background(), func(context.Context) (queryFunc, func(), error) {
		return func(_ context.Context, _ string, dst interface{}) error {
			*dst.(*[]row) = append([]row(nil), rows...)
			return nil
		}, nil, nil
	})
	require.NoError(b, err)
	defer service.Close()
	var failures atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			var dst []row
			if err := service.Query("SELECT Value FROM Sample", &dst); err != nil || len(dst) != len(rows) {
				failures.Add(1)
			}
		}
	})
	b.StopTimer()
	require.Zero(b, failures.Load())
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "queries/s")
}
