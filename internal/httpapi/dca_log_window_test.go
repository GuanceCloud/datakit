// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func testLogFile(t *testing.T, text string) *os.File {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "datakit.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
	return file
}
func TestLogPagesAreContiguousAndPreserveByteOffsets(t *testing.T) {
	var content strings.Builder
	for i := 0; i < 2500; i++ {
		fmt.Fprintf(&content, "INFO 中文 %04d\r\n", i)
	}
	file := testLogFile(t, content.String()+"unfinished")
	latest, err := readLogPage(file, 1000, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.Offsets) != 1000 || !strings.HasPrefix(latest.Text, "INFO 中文 1500") || latest.End != int64(content.Len()) {
		t.Fatalf("invalid latest page: %d %d", len(latest.Offsets), latest.End)
	}
	before := latest.Start
	previous, err := readLogPage(file, 1000, &before, latest.File)
	if err != nil {
		t.Fatal(err)
	}
	before = previous.Start
	first, err := readLogPage(file, 1000, &before, latest.File)
	if err != nil {
		t.Fatal(err)
	}
	if first.HasMore || len(first.Offsets) != 500 || first.Text+previous.Text+latest.Text != content.String() {
		t.Fatal("pagination lost or duplicated lines")
	}
	for _, page := range []*logPage{first, previous, latest} {
		for _, offset := range page.Offsets {
			if offset > 0 && content.String()[offset-1] != '\n' {
				t.Fatal("unaligned offset")
			}
		}
	}
	if _, err := file.WriteString(" completed\n"); err != nil {
		t.Fatal(err)
	}
	next, err := readLogPage(file, 1, nil, latest.File)
	if err != nil || next.Text != "unfinished completed\n" || next.Start != latest.End {
		t.Fatalf("snapshot/tail boundary: %#v %v", next, err)
	}
}
func TestLogPageRejectsStaleAndInvalidCursors(t *testing.T) {
	file := testLogFile(t, strings.Repeat("INFO line\n", 100))
	page, err := readLogPage(file, 10, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	invalid := page.Start + 1
	if _, err := readLogPage(file, 10, &invalid, page.File); !errors.Is(err, errLogFileChanged) {
		t.Fatalf("unaligned cursor: %v", err)
	}
	if _, err := file.WriteAt([]byte("WARN"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := readLogPage(file, 10, &page.Start, page.File); !errors.Is(err, errLogFileChanged) {
		t.Fatalf("changed prefix: %v", err)
	}
	if _, err := readLogPage(file, 1001, nil, ""); err == nil {
		t.Fatal("unbounded line limit accepted")
	}
	if _, err := readLogPage(file, 10, &page.Start, ""); !errors.Is(err, errLogFileChanged) {
		t.Fatal("missing file identity accepted")
	}
}
func TestLogPageBoundsReadsAndHandlesEmptyOrPartialFiles(t *testing.T) {
	for _, text := range []string{"", "partial", "\n"} {
		page, err := readLogPage(testLogFile(t, text), 1000, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if text != "\n" && (page.Text != "" || page.End != 0) {
			t.Fatalf("partial record exposed: %#v", page)
		}
	}
	file := testLogFile(t, strings.Repeat(strings.Repeat("x", 9999)+"\n", 600))
	page, err := readLogPage(file, 1000, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if !page.Limited || len(page.Text) > ws.MaxLogPageBytes || !page.HasMore {
		t.Fatal("page read limit not applied")
	}
	if err := file.Truncate(1); err != nil {
		t.Fatal(err)
	}
	if _, err := readLogPage(file, 10, &page.Start, page.File); !errors.Is(err, errLogFileChanged) {
		t.Fatalf("truncated file: %v", err)
	}
}

func TestLogPageRejectsRotatedFile(t *testing.T) {
	for _, initial := range []string{"", strings.Repeat("INFO same prefix\n", 100)} {
		t.Run(fmt.Sprintf("initial-bytes-%d", len(initial)), func(t *testing.T) {
			file := testLogFile(t, initial)
			page, err := readLogPage(file, 10, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteString(strings.Repeat("INFO old record\n", 2000)); err != nil {
				t.Fatal(err)
			}
			page, err = readLogPage(file, 10, nil, page.File)
			if err != nil {
				t.Fatalf("append invalidated the cursor: %v", err)
			}
			path := file.Name()
			// Closing first allows the same replacement scenario on Windows.
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, path+".1"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(initial+strings.Repeat("WARN new record\n", 2000)), 0o644); err != nil {
				t.Fatal(err)
			}
			rotated, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := rotated.Close(); err != nil {
					t.Error(err)
				}
			}()
			if _, err := readLogPage(rotated, 10, &page.Start, page.File); !errors.Is(err, errLogFileChanged) {
				t.Fatalf("rotated file accepted the old cursor: %v", err)
			}
		})
	}
}
