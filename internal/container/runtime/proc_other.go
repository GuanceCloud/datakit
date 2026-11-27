// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !linux
// +build !linux

package runtime

import "errors"

var errNotSupported = errors.New("non-linux systems are not supported")

func getCPUCores(_ string) (int64, error) { return 0, errNotSupported }

func getHostMemory(_ string) (int64, error) { return 0, errNotSupported }

func getNetworkStat(_ string, _ int) (int64, int64, error) { return 0, 0, errNotSupported }
