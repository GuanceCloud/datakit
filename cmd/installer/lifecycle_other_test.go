// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !windows

package main

func lockFixtureExecutable(path string) (func() error, error) {
	return func() error { return nil }, nil
}
