// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package tailer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/recorder"
)

func TestSingleKeepsCompletedFragmentsDistinct(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode Mode
		log  string
		want []string
	}{
		{"cri", CriLogdMode, "2026-01-01T00:00:00Z stdout P A-\n2026-01-01T00:00:00Z stdout F 01\n2026-01-01T00:00:00Z stdout P B-\n2026-01-01T00:00:00Z stdout F 02\n", []string{"A-01", "B-02"}},
		{"cri-interleaved", CriLogdMode, "2026-01-01T00:00:00Z stdout P A-\n2026-01-01T00:00:00Z stderr F err-02\n2026-01-01T00:00:00Z stdout F 01\n", []string{"err-02", "A-01"}},
		{"docker", DockerJSONLogMode, `{"stream":"stdout","log":"A-"}
{"stream":"stdout","log":"01\n"}
{"stream":"stdout","log":"B-"}
{"stream":"stdout","log":"02\n"}
`, []string{"A-01", "B-02"}},
		{"docker-interleaved", DockerJSONLogMode, `{"stream":"stdout","log":"A-"}
{"stream":"stderr","log":"B-"}
{"stream":"stdout","log":"01\n"}
{"stream":"stderr","log":"02\n"}
`, []string{"A-01", "B-02"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fragments.log")
			appendTo(t, path, tc.log)
			sink := newCountingFeeder()
			single, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(sink), WithTextParserMode(tc.mode))
			require.NoError(t, err)
			defer single.closeFile()
			require.NoError(t, single.readOnce())
			_, got := sink.snapshot()
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSingleSplitsOversizedFragments(t *testing.T) {
	const stamp = "2026-01-01T00:00:00Z "
	path := filepath.Join(t.TempDir(), "fragments.log")
	prefix := stamp + "stdout P AAA \n" + stamp + "stdout P BBB \n" + stamp + "stderr F err\n"
	appendTo(t, path, prefix+stamp+"stdout P CC\n")
	sink := newCountingFeeder()
	s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(sink), WithTextParserMode(CriLogdMode),
		EnableMultiline(true), WithMultilinePattern("^AAA"), WithMaxMultilineLength(8))
	require.NoError(t, err)
	defer s.closeFile()
	require.NoError(t, s.readOnce())
	_, got := sink.snapshot()
	require.Equal(t, []string{"err", "AAA BBB "}, got)
	require.EqualValues(t, len(prefix), s.resumeOffset())

	appendTo(t, path, stamp+"stdout F tail\n")
	s.handleContextCancellation()
	_, got = sink.snapshot()
	require.Equal(t, []string{"err", "AAA BBB ", "CCtail"}, got)
	require.Equal(t, s.offset, s.resumeOffset())
}

func TestSingleFragmentSplitKeepsEncodedCharacter(t *testing.T) {
	for _, tc := range []struct {
		encoding string
		char     string
	}{
		{"utf-8", "中"},
		{"gbk", "\xd6\xd0"},
	} {
		t.Run(tc.encoding, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fragments.log")
			const stamp = "2026-01-01T00:00:00Z stdout "
			appendTo(t, path, stamp+"P 1234567"+tc.char[:1]+"\n"+stamp+"F "+tc.char[1:]+"Z\n")
			sink := newCountingFeeder()
			s, err := NewTailerSingle(path, WithFromBeginning(true), WithFeeder(sink), WithTextParserMode(CriLogdMode),
				WithCharacterEncoding(tc.encoding), WithMaxMultilineLength(8))
			require.NoError(t, err)
			defer s.closeFile()
			require.NoError(t, s.readOnce())
			_, got := sink.snapshot()
			require.Equal(t, []string{"1234567", "中Z"}, got)
		})
	}
}

type rejectingLogFeeder struct {
	*countingFeeder
	reject bool
}

func (f *rejectingLogFeeder) Feed(cat point.Category, pts []*point.Point, opts ...dkio.FeedOption) error {
	if f.reject {
		return errors.New("test feeder rejected batch")
	}
	return f.countingFeeder.Feed(cat, pts, opts...)
}

func TestSingleResumeAfterRestart(t *testing.T) {
	for _, scenario := range []string{"unterminated", "rejected", "unflushed-multiline", "interleaved-fragments", "interleaved-multiline"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			for _, phase := range []string{"read", "resume"} {
				cmd := exec.Command(os.Args[0], "-test.run=^TestSingleResumeWorker$")
				cmd.Env = append(os.Environ(), "DK_TEST_TAILER_DIR="+dir, "DK_TEST_TAILER_SCENARIO="+scenario, "DK_TEST_TAILER_PHASE="+phase)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			}
		})
	}
}

func TestSingleResumeWorker(t *testing.T) {
	dir := os.Getenv("DK_TEST_TAILER_DIR")
	if dir == "" {
		t.Skip("subprocess for restart test")
	}
	scenario := os.Getenv("DK_TEST_TAILER_SCENARIO")
	resume := os.Getenv("DK_TEST_TAILER_PHASE") == "resume"
	require.NoError(t, recorder.Init(filepath.Join(dir, "history")))
	path := filepath.Join(dir, "app.log")
	sink := &rejectingLogFeeder{countingFeeder: newCountingFeeder()}
	opts := []Option{WithFromBeginning(true), WithFeeder(sink)}
	if scenario == "unflushed-multiline" || scenario == "interleaved-multiline" {
		opts = append(opts, EnableMultiline(true), WithMultilinePattern("^START"))
	}
	const criTimestamp = "2026-01-01T00:00:00Z "
	first := "001\n"
	if scenario == "interleaved-fragments" || scenario == "interleaved-multiline" {
		opts = append(opts, WithTextParserMode(CriLogdMode))
		first = criTimestamp + "stdout F " + first
	}
	if !resume {
		appendTo(t, path, first)
	}
	single, err := NewTailerSingle(path, opts...)
	require.NoError(t, err)
	defer single.cleanup()

	if !resume {
		require.NoError(t, single.readOnce())
		switch scenario {
		case "unterminated":
			appendTo(t, path, "half-")
		case "rejected":
			sink.reject = true
			appendTo(t, path, "002\n")
		case "unflushed-multiline":
			appendTo(t, path, "START\n")
		case "interleaved-multiline":
			appendTo(t, path, criTimestamp+"stdout P A-\n"+criTimestamp+"stderr F START\n"+criTimestamp+"stdout F 01\n")
		case "interleaved-fragments":
			appendTo(t, path, criTimestamp+"stdout P A-\n"+criTimestamp+"stderr P B-\n"+criTimestamp+"stdout F 01\n")
		}
		require.NoError(t, single.readOnce())
		if scenario == "interleaved-fragments" {
			_, got := sink.snapshot()
			require.Equal(t, []string{"001", "A-01"}, got)
			require.EqualValues(t, len(first), single.resumeOffset())
		}
		if scenario == "rejected" {
			sink.reject = false
			appendTo(t, path, "003\n")
			require.NoError(t, single.readOnce())
		}
		if scenario == "unflushed-multiline" || scenario == "interleaved-multiline" {
			sink.reject = true
		}
		single.handleContextCancellation()
		return
	}

	switch scenario {
	case "unterminated":
		appendTo(t, path, "002\n")
	case "unflushed-multiline":
		appendTo(t, path, "continuation\n")
	case "interleaved-fragments":
		appendTo(t, path, criTimestamp+"stderr F 02\n")
	}
	single.handleContextCancellation()
	_, got := sink.snapshot()
	switch scenario {
	case "unterminated":
		require.Equal(t, []string{"half-002"}, got)
	case "rejected":
		require.Equal(t, []string{"002", "003"}, got)
	case "unflushed-multiline":
		require.Equal(t, []string{"START\ncontinuation"}, got)
	case "interleaved-multiline":
		require.Equal(t, []string{"START\nA-01"}, got)
	case "interleaved-fragments":
		require.Equal(t, []string{"A-01", "B-02"}, got)
		require.Equal(t, single.offset, single.resumeOffset())
	}
}
