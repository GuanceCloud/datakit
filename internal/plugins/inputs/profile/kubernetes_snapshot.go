// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package profile

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/profile/metrics"
)

const (
	maxKubernetesSnapshotDecodedSize = 16 * MiB
	snapshotReadBufferSize           = 64 * 1024
	profileSourceHeader              = "X-Datakit-Profile-Source"
	kubernetesSnapshotSource         = "kubernetes-snapshot"
)

// collect preserves the captured file, including the first heap after discovery
// or a restart. No process-wide counters are turned into interval deltas here.
func (c *goProfileTargetCollector) collect(ctx context.Context, types []string, duration time.Duration, tags map[string]string) error {
	var firstErr error
	for _, kind := range types {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, ok := profileConfigMap[kind]
		if !ok {
			return fmt.Errorf("unsupported profile type %q", kind)
		}
		params := cloneURLValues(item.params)
		if kind == "cpu" {
			seconds := int(duration.Round(time.Second) / time.Second)
			if seconds < 1 {
				seconds = 1
			}
			params.Set("seconds", strconv.Itoa(seconds))
		}
		start := time.Now()
		data, err := c.profiler.pullProfileData(ctx, item.path, params)
		end := time.Now()
		if err == nil {
			err = validateSnapshot(ctx, data.Bytes(), c.profiler.input.GetBodySizeLimit())
		}
		if err == nil {
			name := strings.TrimPrefix(item.fileName, "delta-")
			err = pushProfileData(&pushProfileDataOpt{
				startTime: start, endTime: end, profiledatas: []*profileData{{fileName: name, buf: data}},
				endPoint: safeProfileURL(c.profiler.url), inputTags: tags, Input: c.profiler.input,
				inputNameSuffix: "/go", rawSnapshot: true,
			}, &metrics.Metadata{
				Language: metrics.Golang, Format: metrics.PPROF, Profiler: metrics.GoPProf,
				Start: metrics.NewRFC3339Time(start), End: metrics.NewRFC3339Time(end),
				Attachments: []string{name}, TagsProfiler: metrics.JoinTags(tags), SubCustomTags: metrics.JoinTags(tags),
			}, c.profiler.input.GetBodySizeLimit())
		}
		if err != nil {
			log.Warnf("profile for %s error: %s", kind, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// validateSnapshot checks the gzip checksum and protobuf framing using one
// fixed buffer. Symbol resolution and semantic validation belong to the parser.
func validateSnapshot(ctx context.Context, data []byte, bodyLimit int64) error {
	limit := int64(maxKubernetesSnapshotDecodedSize)
	if bodyLimit < limit {
		limit = bodyLimit
	}
	var reader io.Reader = bytes.NewReader(data)
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return fmt.Errorf("invalid gzip profile: %w", err)
		}
		defer gz.Close() //nolint:errcheck // Read to EOF below verifies the checksum.
		reader = gz
	}
	s := snapshotWireReader{reader: bufio.NewReaderSize(reader, snapshotReadBufferSize), ctx: ctx}
	if err := s.message(limit, "profile"); err != nil {
		return fmt.Errorf("invalid profile snapshot: %w", err)
	}
	if _, err := s.reader.Peek(1); err != io.EOF {
		if err != nil {
			return fmt.Errorf("invalid profile snapshot: %w", err)
		}
		return fmt.Errorf("decompressed profile exceeds %d bytes", limit)
	}
	if s.sampleTypes == 0 || s.strings == 0 {
		return fmt.Errorf("invalid profile snapshot: missing sample types or string table")
	}
	return ctx.Err()
}

type snapshotWireReader struct {
	reader               *bufio.Reader
	ctx                  context.Context
	count                int64
	sampleTypes, strings int
}

func (s *snapshotWireReader) varint(end int64) (uint64, error) {
	var value uint64
	for shift := uint(0); shift < 70; shift += 7 {
		if s.count >= end {
			return 0, io.ErrUnexpectedEOF
		}
		b, err := s.reader.ReadByte()
		if err != nil {
			if err == io.EOF && shift != 0 {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		s.count++
		if shift == 63 && b > 1 {
			return 0, fmt.Errorf("varint overflow")
		}
		value |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return value, nil
		}
	}
	return 0, fmt.Errorf("varint overflow")
}

func (s *snapshotWireReader) discard(size int64) error {
	for size > 0 {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		n := size
		if n > snapshotReadBufferSize {
			n = snapshotReadBufferSize
		}
		read, err := s.reader.Discard(int(n))
		s.count += int64(read)
		if err != nil {
			return io.ErrUnexpectedEOF
		}
		size -= int64(read)
	}
	return nil
}

func (s *snapshotWireReader) message(end int64, kind string) error {
	for s.count < end {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		tag, err := s.varint(end)
		if err == io.EOF && kind == "profile" {
			return nil
		}
		if err != nil {
			return io.ErrUnexpectedEOF
		}
		field, wire := tag>>3, tag&7
		if field == 0 || field > (1<<29)-1 {
			return fmt.Errorf("invalid field number")
		}
		child, packed := snapshotField(kind, field)
		if snapshotScalar(kind, field) && wire != 0 {
			return fmt.Errorf("invalid scalar wire type")
		}
		if kind == "profile" && field == 6 && wire != 2 {
			return fmt.Errorf("invalid string table wire type")
		}
		if child != "" && wire != 2 {
			return fmt.Errorf("invalid message wire type")
		}
		if packed && wire != 0 && wire != 2 {
			return fmt.Errorf("invalid packed wire type")
		}
		switch wire {
		case 0:
			_, err = s.varint(end)
		case 1, 5:
			size := int64(8)
			if wire == 5 {
				size = 4
			}
			if size > end-s.count {
				return io.ErrUnexpectedEOF
			}
			err = s.discard(size)
		case 2:
			var size uint64
			size, err = s.varint(end)
			if err != nil {
				return err
			}
			if size > uint64(end-s.count) {
				return fmt.Errorf("profile length exceeds decoded limit or enclosing message")
			}
			next := s.count + int64(size)
			if kind == "profile" && field == 1 {
				s.sampleTypes++
			}
			if kind == "profile" && field == 6 {
				if s.strings == 0 && size != 0 {
					return fmt.Errorf("first string table entry must be empty")
				}
				s.strings++
			}
			switch {
			case child != "":
				err = s.message(next, child)
			case packed:
				for s.count < next && err == nil {
					if s.count&4095 == 0 {
						err = s.ctx.Err()
						if err != nil {
							break
						}
					}
					_, err = s.varint(next)
				}
			default:
				err = s.discard(int64(size))
			}
		default:
			return fmt.Errorf("unsupported wire type %d", wire)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func snapshotScalar(kind string, field uint64) bool {
	switch kind {
	case "profile":
		return field == 7 || field == 8 || field == 9 || field == 10 || field == 12 || field == 14
	case "value_type":
		return field == 1 || field == 2
	case "label":
		return field >= 1 && field <= 4
	case "mapping":
		return field >= 1 && field <= 10
	case "location":
		return field == 1 || field == 2 || field == 3 || field == 5
	case "function":
		return field >= 1 && field <= 5
	case "line":
		return field >= 1 && field <= 3
	}
	return false
}

func snapshotField(kind string, field uint64) (string, bool) {
	switch kind {
	case "profile":
		switch field {
		case 1, 11:
			return "value_type", false
		case 2:
			return "sample", false
		case 3:
			return "mapping", false
		case 4:
			return "location", false
		case 5:
			return "function", false
		case 13:
			return "", true
		}
	case "sample":
		if field == 3 {
			return "label", false
		}
		if field == 1 || field == 2 {
			return "", true
		}
	case "location":
		if field == 4 {
			return "line", false
		}
	}
	return "", false
}
