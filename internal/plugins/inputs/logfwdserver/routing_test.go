// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

//go:build !windows

package logfwdserver

import (
	"testing"

	"github.com/GuanceCloud/cliutils/network/ws"
	"github.com/GuanceCloud/cliutils/point"
	gws "github.com/gobwas/ws"
	"github.com/stretchr/testify/require"
)

func TestLogMessageOutputCategories(t *testing.T) {
	for _, tc := range []struct {
		name       string
		field      string
		categories []point.Category
		wantError  string
	}{
		{name: "legacy message", categories: []point.Category{point.Logging}},
		{
			name:       "security only",
			field:      `,"output_categories":["security_logging"]`,
			categories: []point.Category{point.SecurityLogging},
		},
		{
			name:       "dual output with duplicates",
			field:      `,"output_categories":["security_logging","logging","logging"]`,
			categories: []point.Category{point.Logging, point.SecurityLogging},
		},
		{
			name:      "empty",
			field:     `,"output_categories":[]`,
			wantError: "output_categories cannot be empty",
		},
		{
			name:      "unknown category",
			field:     `,"output_categories":["unknown"]`,
			wantError: "output_categories accepts only logging and security_logging",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			feeder := &logfwdCaptureFeeder{}
			input := &Input{feeder: feeder, server: &ws.Server{}}
			input.setupMessageHandler()

			payload := `{"source":"audit","log":"audit record","storage_index":"archive"` + tc.field + "}"
			err := input.server.MsgHandler(input.server, nil, []byte(payload), gws.OpText)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.Empty(t, feeder.feeds)
				return
			}
			require.NoError(t, err)
			require.Len(t, feeder.feeds, len(tc.categories))

			for i, category := range tc.categories {
				feed := feeder.feeds[i]
				require.Equal(t, category, feed.category)
				require.Len(t, feed.points, 1)
				require.Equal(t, "audit record", feed.points[0].Get("message"))
				if category == point.Logging {
					require.Equal(t, "archive", feed.storageIndex)
					require.Equal(t, "logfwd.audit.archive", feed.feedSource)
				} else {
					require.Empty(t, feed.storageIndex)
					require.Equal(t, "logfwd.audit", feed.feedSource)
				}
			}
			if len(feeder.feeds) == 2 {
				logging, security := feeder.feeds[0].points[0], feeder.feeds[1].points[0]
				require.Equal(t, logging.Time(), security.Time())
				logging.Set("message", "changed by logging pipeline")
				require.Equal(t, "audit record", security.Get("message"))
			}
		})
	}
}
