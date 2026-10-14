// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !windows

package downloader

import "os"

func replaceFile(source, target string) error {
	return os.Rename(source, target)
}
