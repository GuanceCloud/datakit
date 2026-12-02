// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package logfwd

import (
	"context"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
)

func buildTailerOptions(ctx context.Context, cfg *logConfig, fn tailer.ForwardFunc) []tailer.Option {
	opts := []tailer.Option{
		tailer.WithSource(cfg.Source),
		tailer.WithService(cfg.Service),
		tailer.WithStorageIndex(cfg.StorageIndex),
		tailer.WithJSONAsFields(cfg.JSONAsFields),
		tailer.WithCharacterEncoding(cfg.CharacterEncoding),
		tailer.WithPipeline(cfg.Pipeline),
		tailer.EnableMultiline(true),
		tailer.WithFromBeginning(cfg.FromBeginning),
		tailer.WithFileSizeThreshold(cfg.FromBeginningThresholdSize),
		tailer.WithRemoveAnsiEscapeCodes(cfg.RemoveAnsiEscapeCodes),
		tailer.WithIgnoreDeadLog(time.Hour * 12),
		tailer.WithExtraTags(cfg.Tags),
		tailer.WithLogfwdSidecar(ctx),
		tailer.WithForwardFunc(fn),
	}
	if cfg.autoMultiline {
		opts = append(opts, tailer.WithAutoMultilineExtraPatterns(nil))
	} else {
		opts = append(opts, tailer.WithMultilinePattern(cfg.multilinePattern))
	}

	switch cfg.Type {
	case "file":
		opts = append(opts, tailer.WithTextParserMode(tailer.FileMode))
	case runtime.DockerRuntime:
		opts = append(opts, tailer.WithTextParserMode(tailer.DockerJSONLogMode))
	default:
		opts = append(opts, tailer.WithTextParserMode(tailer.CriLogdMode))
	}

	return opts
}

func forwardFunc(cfg *logConfig, send func([]byte) error) tailer.ForwardFunc {
	return func(_, text string, fields map[string]interface{}) error {
		msg := message{
			Type:             "1",
			Source:           cfg.Source,
			OutputCategories: cfg.OutputCategories,
			StorageIndex:     cfg.StorageIndex,
			JSONAsFields:     cfg.JSONAsFields,
			Pipeline:         cfg.Pipeline,
			Log:              text,
			Tags:             cfg.Tags,
			Fields:           fields,
		}
		data, err := msg.json()
		if err != nil {
			return err
		}
		return send(data)
	}
}
