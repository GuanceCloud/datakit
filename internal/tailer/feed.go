// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package tailer

import (
	"fmt"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/lang"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func (cfg *config) feedLogs(source string, pts []*point.Point) error {
	return cfg.outputs.Feed(pts, func(cat point.Category, batch []*point.Point) error {
		name := source
		opts := []dkio.FeedOption{dkio.WithPipelineOption(&lang.LogOption{
			ScriptMap: map[string]string{cfg.source: cfg.pipeline},
		})}
		if cat == point.Logging && cfg.storageIndex != "" {
			opts = append(opts, dkio.WithStorageIndex(cfg.storageIndex))
			name = dkio.FeedSource(source, cfg.storageIndex)
		}
		err := cfg.feeder.Feed(cat, batch, append(opts, dkio.WithSource(name))...)
		if err != nil {
			return fmt.Errorf("%s: %w", cat, err)
		}
		return nil
	})
}
