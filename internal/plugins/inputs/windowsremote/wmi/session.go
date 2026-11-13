// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package wmi

import (
	"context"
	"errors"
	"reflect"
	"time"
)

var (
	ErrInvalidEntityType = errors.New("wmi: invalid entity type")
	ErrResultLimit       = errors.New("wmi: result exceeds 4096 rows")
)

const queryTimeout = 30 * time.Second

type queryFunc func(context.Context, string, interface{}) error

type queryRequest struct {
	ctx      context.Context
	query    string
	dst      interface{}
	finished chan error
}

// SWbemServices serializes calls on the COM worker and owns its lifetime.
type SWbemServices struct {
	ctx     context.Context
	cancel  context.CancelFunc
	queries chan queryRequest
	done    chan struct{}
}

// open and its cleanup run on the worker, preserving COM thread affinity.
func startServices(parent context.Context, open func(context.Context) (queryFunc, func(), error)) (*SWbemServices, error) {
	ctx, cancel := context.WithCancel(parent)
	s := &SWbemServices{ctx: ctx, cancel: cancel, queries: make(chan queryRequest), done: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		defer close(s.done)
		initCtx, initCancel := context.WithTimeout(ctx, queryTimeout)
		query, cleanup, err := open(initCtx)
		initCancel()
		if cleanup != nil {
			defer cleanup()
		}
		ready <- err
		if err != nil {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-s.queries:
				if err := req.ctx.Err(); err != nil {
					req.finished <- err
					continue
				}
				req.finished <- query(req.ctx, req.query, req.dst)
			}
		}
	}()
	select {
	case err := <-ready:
		if err != nil {
			cancel()
			<-s.done
			return nil, err
		}
		return s, nil
	case <-ctx.Done():
		cancel()
		<-s.done
		return nil, ctx.Err()
	}
}

func (s *SWbemServices) Close() error {
	s.cancel()
	<-s.done
	return nil
}

func (s *SWbemServices) Query(query string, dst interface{}, _ ...interface{}) error {
	ctx, cancel := context.WithTimeout(s.ctx, queryTimeout)
	defer cancel()
	return s.QueryContext(ctx, query, dst)
}

func (s *SWbemServices) QueryContext(ctx context.Context, query string, dst interface{}) error {
	value := reflect.ValueOf(dst)
	if value.Kind() != reflect.Ptr || value.IsNil() || value.Elem().Kind() != reflect.Slice {
		return ErrInvalidEntityType
	}
	elem := value.Elem().Type().Elem()
	if elem.Kind() == reflect.Ptr {
		elem = elem.Elem()
	}
	if elem.Kind() != reflect.Struct {
		return ErrInvalidEntityType
	}
	// A canceled caller can reuse dst immediately; only the worker touches this copy.
	private := reflect.New(value.Elem().Type())
	callCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer func() { stop(); cancel() }()
	req := queryRequest{ctx: callCtx, query: query, dst: private.Interface(), finished: make(chan error, 1)}
	select {
	case <-callCtx.Done():
		return callCtx.Err()
	case <-s.done:
		return context.Canceled
	case s.queries <- req:
	}
	select {
	case <-callCtx.Done():
		return callCtx.Err()
	case err := <-req.finished:
		if err != nil {
			return err
		}
		if err := callCtx.Err(); err != nil {
			return err
		}
		value.Elem().Set(private.Elem())
		return nil
	}
}
