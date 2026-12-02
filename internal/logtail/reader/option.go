// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package reader

// DefaultMaxLineLength is the default limit for buffering an unfinished log line.
const DefaultMaxLineLength = 512 << 10

type option struct {
	bufSize              int
	maxLineLength        int
	disablePreviousBlock bool
	separator            LineSeparator
	flushTailOnEOF       bool
}

type Option func(*option)

func WithBufSize(n int) Option       { return func(opt *option) { opt.bufSize = n } }
func WithMaxLineLength(n int) Option { return func(opt *option) { opt.maxLineLength = n } }
func DisablePreviousBlock() Option   { return func(opt *option) { opt.disablePreviousBlock = true } }
func WithLineSeparator(s LineSeparator) Option {
	return func(opt *option) { opt.separator = s }
}

// WithTailOnEOF emits a final line when a stream ends without a newline.
func WithTailOnEOF() Option { return func(opt *option) { opt.flushTailOnEOF = true } }

func defaultOption() *option {
	return &option{
		bufSize:              1024 * 64, // 64 KiB
		maxLineLength:        DefaultMaxLineLength,
		disablePreviousBlock: false,
	}
}
