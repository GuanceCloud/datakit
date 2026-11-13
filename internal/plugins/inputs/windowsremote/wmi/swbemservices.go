// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build windows

package wmi

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"time"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

const maxResultRows = 4096

var (
	ole32               = windows.NewLazySystemDLL("ole32.dll")
	enableCancellation  = ole32.NewProc("CoEnableCallCancellation")
	disableCancellation = ole32.NewProc("CoDisableCallCancellation")
	cancelCall          = ole32.NewProc("CoCancelCall")
)

func InitializeSWbemServices(c *Client, args []interface{}) (*SWbemServices, error) {
	return InitializeSWbemServicesContext(context.Background(), c, args)
}

func InitializeSWbemServicesContext(ctx context.Context, c *Client, args []interface{}) (*SWbemServices, error) {
	return startServices(ctx, func(ctx context.Context) (queryFunc, func(), error) {
		runtime.LockOSThread()
		releases := []func(){runtime.UnlockOSThread}
		cleanup := func() {
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
		}
		err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
		if err != nil && err.(*ole.OleError).Code() != S_FALSE {
			return nil, cleanup, err
		}
		releases = append(releases, ole.CoUninitialize)
		hr, _, _ := enableCancellation.Call(0)
		if hr != 0 {
			return nil, cleanup, fmt.Errorf("CoEnableCallCancellation: 0x%x", hr)
		}
		releases = append(releases, func() { _, _, _ = disableCancellation.Call(0) })
		unknown, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
		if err != nil {
			return nil, cleanup, err
		}
		if unknown == nil {
			return nil, cleanup, ErrNilCreateObject
		}
		releases = append(releases, func() { unknown.Release() })
		locator, err := unknown.QueryInterface(ole.IID_IDispatch)
		if err != nil {
			return nil, cleanup, err
		}
		releases = append(releases, func() { locator.Release() })
		var raw *ole.VARIANT
		err = cancellableCall(ctx, func() error {
			var err error
			raw, err = oleutil.CallMethod(locator, "ConnectServer", args...)
			return err
		})
		if raw != nil {
			releases = append(releases, func() { _ = raw.Clear() })
		}
		if err != nil {
			return nil, cleanup, err
		}
		service := raw.ToIDispatch()
		if service == nil {
			return nil, cleanup, fmt.Errorf("ConnectServer returned no service")
		}
		return func(ctx context.Context, query string, dst interface{}) error {
			return cancellableCall(ctx, func() error { return queryService(ctx, c, service, query, dst) })
		}, cleanup, nil
	})
}

// COM must enable cancellation on the calling thread before entering an RPC.
// Join the watcher before the thread can be reused for another request.
func cancellableCall(ctx context.Context, call func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	threadID := windows.GetCurrentThreadId()
	finished, joined := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(joined)
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			_, _, _ = cancelCall.Call(uintptr(threadID), 0)
			select {
			case <-finished:
				return
			case <-ticker.C:
			}
		}
	}()
	err := call()
	close(finished)
	<-joined
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func queryService(ctx context.Context, client *Client, service *ole.IDispatch, query string, dst interface{}) error {
	value := reflect.ValueOf(dst).Elem()
	mat, elemType := checkMultiArg(value)
	// Forward-only, semisynchronous enumeration avoids materializing Count and retaining all COM objects.
	raw, err := oleutil.CallMethod(service, "ExecQuery", query, "WQL", 48)
	if raw != nil {
		defer raw.Clear()
	}
	if err != nil {
		return err
	}
	result := raw.ToIDispatch()
	if result == nil {
		return fmt.Errorf("ExecQuery returned no result")
	}
	property, err := result.GetProperty("_NewEnum")
	if err != nil {
		return err
	}
	defer property.Clear()
	enum, err := property.ToIUnknown().IEnumVARIANT(ole.IID_IEnumVariant)
	if err != nil {
		return err
	}
	defer enum.Release()
	value.Set(reflect.MakeSlice(value.Type(), 0, 0))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, length, err := enum.Next(1)
		if length == 0 {
			if oleErr, ok := err.(*ole.OleError); ok && oleErr.Code() == S_FALSE {
				return nil
			}
			return err
		}
		if err != nil {
			_ = item.Clear()
			return err
		}
		if value.Len() >= maxResultRows {
			_ = item.Clear()
			return ErrResultLimit
		}
		entry := reflect.New(elemType)
		err = client.loadEntity(entry.Interface(), item.ToIDispatch())
		_ = item.Clear()
		if err != nil {
			return err
		}
		if mat != multiArgTypeStructPtr {
			entry = entry.Elem()
		}
		value.Set(reflect.Append(value, entry))
	}
}
