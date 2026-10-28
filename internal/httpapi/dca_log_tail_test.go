// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSeekCompleteLogTail(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		window     int64
		want       string
	}{
		{"small", "INFO 中文\n", 2000, "INFO 中文\n"},
		{"partial", "earlier\nINFO 中文\nWARN next\n", 20, "WARN next\n"},
		{"boundary", "old\nnew\n", 4, "new\n"},
		{"no complete line", "incomplete", 3, ""},
		{"empty", "", 2000, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "datakit.log")
			if err := os.WriteFile(path, []byte(tc.text), 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := seekCompleteLogTail(file, int64(len(tc.text)), tc.window); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
