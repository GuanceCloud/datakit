// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package tailer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/constants"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/encoding"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/ansi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/jsonfields"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/multiline"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/openfile"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/reader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/recorder"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/textparser"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline"
)

const (
	defaultSleepDuration = time.Second
	checkInterval        = time.Second * 3
	// After an empty read the tailer polls the path for rotation, starting at
	// minEmptyReadSleep and backing off to maxEmptyReadSleep while idle. A file
	// that is created at the path and rotated away again within one sleep is
	// never opened. While data keeps arriving the sleep stays at 250 ms, which
	// follows files that live at the path for longer than that (docker
	// json-file max-size=10m up to ~40 MB/s). After an idle period the sleep
	// has grown to 1 s, so the first files of a burst are followed only if each
	// lives at the path for longer than about 1 s (10 MB files: up to ~10 MB/s).
	minEmptyReadSleep = time.Millisecond * 250
	maxEmptyReadSleep = time.Second
	maxDrainDuration  = time.Minute * 5
	maxRetryAttempts  = 3
)

type Single struct {
	config   *config
	filepath string
	feedName string

	file           *os.File
	inode          string
	recordKey      string
	insideFilepath string
	reader         reader.Reader

	offset          int64
	readLines       int64
	stdoutFragments []byte
	stderrFragments []byte
	// Replay all overlapping fragments from their first start until both
	// streams finish. Starting inside that span can replay a bare suffix.
	partialReplayOffset int64
	multilineOffset     int64
	// The first failed batch remains eligible for replay on the next open.
	failedFeedOffset *int64

	decoder   *encoding.Decoder
	multiline *multiline.Multiline

	extraTags map[string]string

	updates    optionUpdates
	cancelFunc context.CancelFunc

	log *logger.Logger

	// 状态管理
	isRunning  atomic.Bool
	startTime  time.Time
	retryCount int32

	// fileInfo is the stat of the open descriptor, taken at open and reopen.
	// The identity of an open descriptor never changes, so the rotation check
	// on an empty read only needs one stat of the path to compare against it.
	fileInfo       os.FileInfo
	emptyReadSleep time.Duration
	// Publish both identities together so the final scan can run during rotation.
	sidecarFiles atomic.Pointer[sidecarFileIdentities]
	// multilineWritten is when the last line went into the multiline buffer.
	multilineWritten time.Time
}

type sidecarFileIdentities struct {
	current os.FileInfo
	drained os.FileInfo // most recent descriptor drained before switching to current
}

func NewTailerSingle(filepath string, opts ...Option) (*Single, error) {
	if filepath == "" {
		return nil, fmt.Errorf("filepath cannot be empty")
	}

	t := &Single{
		filepath: filepath,
		updates:  optionUpdates{pending: make(chan []Option, 1)},
		log:      logger.SLogger("logging/unknown"),
	}

	if err := t.applyOptions(opts); err != nil {
		return nil, fmt.Errorf("failed to apply options: %w", err)
	}
	if err := t.setupFile(); err != nil {
		return nil, fmt.Errorf("failed to setup file: %w", err)
	}

	return t, nil
}

func (t *Single) applyOptions(opts []Option) error {
	// 初始化配置
	t.config = defaultConfig()
	for _, opt := range opts {
		opt(t.config)
	}

	t.log = logger.SLogger("logging/" + t.config.source)

	t.feedName = dkio.FeedSource("logging", t.config.source)

	if t.config.insideFilepathFunc != nil {
		t.insideFilepath = t.config.insideFilepathFunc(t.filepath)
	}

	if t.config.characterEncoding != "" {
		decoder, err := encoding.NewDecoder(t.config.characterEncoding)
		if err != nil {
			return fmt.Errorf("new decoder failed: %w", err)
		}
		t.decoder = decoder
	} else {
		t.decoder = nil
	}

	if t.config.enableMultiline {
		multi, err := newMultiline(t.config)
		if err != nil {
			return fmt.Errorf("new multiline failed: %w", err)
		}
		t.multiline = multi
	} else {
		t.multiline = nil
	}

	t.extraTags = make(map[string]string)
	for k, v := range t.config.extraTags {
		if t.shouldAddField(k) {
			t.extraTags[k] = v
		}
	}

	return nil
}

func (t *Single) openFile() (*os.File, os.FileInfo, error) {
	regularOnly := t.config.sidecarCtx != nil
	f, err := openfile.OpenFile(t.filepath, regularOnly)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && regularOnly && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular log file", t.filepath)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func (t *Single) lineSeparator() reader.LineSeparator {
	if t.config.mode == DockerJSONLogMode || t.config.mode == CriLogdMode {
		// The runtime envelope uses byte LF regardless of the payload encoding.
		return reader.LineFeed
	}
	return reader.LineSeparatorForEncoding(t.config.characterEncoding)
}

func (t *Single) setupFile() error {
	t.log.Debugf("setting up file: %s", t.filepath)

	var err error
	t.file, t.fileInfo, err = t.openFile()
	if err != nil {
		return fmt.Errorf("failed to open file %s: %w", t.filepath, err)
	}
	t.reader = reader.NewReader(t.file, reader.WithLineSeparator(t.lineSeparator()))
	t.inode, t.recordKey = openfile.FileIdentity(t.filepath, t.fileInfo)
	if t.config.sidecarCtx != nil {
		t.sidecarFiles.Store(&sidecarFileIdentities{current: t.fileInfo})
	}

	t.log.Debugf("file opened successfully: %s, inode: %s", t.filepath, t.inode)

	if err := t.seekOffset(); err != nil {
		t.log.Warnf("failed to set position for file %s: %s", t.filepath, err)
		// 关闭文件句柄，避免资源泄漏
		if t.file != nil {
			if closeErr := t.file.Close(); closeErr != nil {
				t.log.Warnf("failed to close file %s: %s", t.filepath, closeErr)
			}
			t.file = nil
		}
		return fmt.Errorf("failed to set position for file %s: %w", t.filepath, err)
	}

	t.log.Debugf("file setup completed: %s, offset: %d", t.filepath, t.offset)
	return nil
}

// PrepareRun creates a derived context and sets cancelFunc before the goroutine starts.
// This eliminates the race window between t.g.Go() and cancelFunc assignment in Run(),
// which could cause goroutine leaks when Close() is called before Run() reaches cancelFunc = cancel.
func (t *Single) PrepareRun(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	t.cancelFunc = cancel
	return ctx
}

func (t *Single) Run(ctx context.Context) {
	if !t.isRunning.CompareAndSwap(false, true) {
		t.log.Warn("single tailer is already running")
		return
	}

	t.startTime = time.Now()
	t.log.Infof("starting tailer for file: %s, source: %s", t.filepath, t.config.source)

	// If cancelFunc was not pre-set by PrepareRun, create it now (backward compatible).
	if t.cancelFunc == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		t.cancelFunc = cancel
	}

	cancel := t.cancelFunc
	defer func() {
		cancel()
		t.isRunning.Store(false)
		t.cleanup()
	}()

	t.forwardMessage(ctx)
	t.log.Infof("tailer for file %s has stopped, source: %s", t.filepath, t.config.source)
}

func (t *Single) Close() {
	if t.cancelFunc != nil {
		t.cancelFunc()
	}
}

func (t *Single) UpdateOptions(newOpts []Option) {
	t.updates.replace(newOpts)
}

func (t *Single) cleanup() {
	t.log.Debugf("cleaning up file: %s", t.filepath)

	t.recordPosition()
	t.closeFile()

	t.log.Infof("cleanup completed for file: %s", t.filepath)
}

func (t *Single) seekOffset() error {
	if t.file == nil {
		return fmt.Errorf("unexpected file pointer")
	}

	var err error

	// 使用记录的位置
	data := recorder.Get(t.recordKey)
	if data != nil {
		offset := data.Offset
		var size int64

		if stat, err := t.file.Stat(); err != nil {
			t.log.Warnf("open file %s err %s, ignored", t.filepath, err)
		} else {
			size = stat.Size()
		}

		if offset > size {
			t.log.Infof("position %d larger than file size %d, file may have been truncated", offset, size)
		} else {
			offset -= offset % int64(t.lineSeparator().Width())
			t.offset, err = t.file.Seek(offset, io.SeekStart)
			if err != nil {
				t.log.Warnf("seek to offset %d failed: %s", offset, err)
				return err
			}

			t.log.Infof("set position %d for file %s", offset, t.filepath)
			return nil
		}
	}
	t.log.Infof("not found position for recorder key %s", t.recordKey)

	// 使用 fromBeginning 配置
	if t.config.fromBeginning {
		t.offset, err = t.file.Seek(0, io.SeekStart)
		t.log.Infof("set start position for file %s", t.filepath)
		return err
	}

	// 使用文件大小阈值
	if stat, _err := os.Stat(t.filepath); _err == nil {
		size := stat.Size()
		if size < t.config.fileSizeThreshold {
			t.offset, err = t.file.Seek(0, io.SeekStart)
			t.log.Infof("set start position for file %s, because file size %d < %d",
				t.filepath, size, t.config.fileSizeThreshold)
			return err
		}
	}

	// 使用文件末尾
	t.offset, err = t.file.Seek(0, io.SeekEnd)
	if err == nil && t.lineSeparator().Width() == 2 && t.offset%2 != 0 {
		// The writer may not have finished writing the last UTF-16 code unit.
		t.offset, err = t.file.Seek(-1, io.SeekCurrent)
	}
	t.log.Infof("set end position for file %s and offset=%d", t.filepath, t.offset)

	return err
}

func (t *Single) hasPartialFragments() bool {
	return len(t.stdoutFragments) != 0 || len(t.stderrFragments) != 0
}

// resumeOffset can replay a delivered prefix of a batch or a buffered record.
func (t *Single) resumeOffset() int64 {
	offset := t.offset - int64(t.reader.PendingBytes())
	if t.hasPartialFragments() {
		offset = min(offset, t.partialReplayOffset)
	}
	if t.multiline != nil && t.multiline.BuffLength() != 0 {
		offset = min(offset, t.multilineOffset)
	}
	if t.failedFeedOffset != nil {
		offset = min(offset, *t.failedFeedOffset)
	}
	return max(0, offset)
}

func (t *Single) recordPosition() {
	if t.offset == 0 && recorder.Get(t.recordKey) == nil {
		return
	}
	c := &recorder.MetaData{Source: t.config.source, Offset: t.resumeOffset()}

	if err := recorder.SetAndFlush(t.recordKey, c); err != nil {
		t.log.Debugf("recording cache %s err: %s", c, err)
	}
}

func (t *Single) closeFile() {
	if t.file == nil {
		t.log.Debugf("file already closed: %s", t.filepath)
		return
	}

	if err := t.file.Close(); err != nil {
		t.log.Warnf("failed to close file %s: %s", t.filepath, err)
	} else {
		t.log.Debugf("file closed successfully: %s", t.filepath)
	}

	t.file = nil
}

func (t *Single) rewindTruncatedFile() error {
	if _, err := t.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// Any unfinished physical line belonged to the contents before truncation.
	t.reader = reader.NewReader(t.file, reader.WithLineSeparator(t.lineSeparator()))
	t.offset = 0
	t.partialReplayOffset = 0
	t.multilineOffset = 0
	t.failedFeedOffset = nil
	t.emptyReadSleep = 0
	rotateCounter.WithLabelValues(t.config.source).Inc()
	return nil
}

// Pin the replacement before draining the old descriptor. The path may rotate
// again while the old file is still being read.
func (t *Single) reopen(rotated os.FileInfo) (shouldExit bool, err error) {
	if rotated != nil && os.SameFile(t.fileInfo, rotated) {
		// Honor the observed truncation even if the writer has already refilled the file.
		return false, t.rewindTruncatedFile()
	}
	next, info, err := t.openFile()
	if err != nil {
		return false, err
	}
	if rotated != nil && os.SameFile(t.fileInfo, info) {
		_ = next.Close()
		if info.Size() < t.offset {
			return false, t.rewindTruncatedFile()
		}
		return false, nil
	}
	if rotated != nil && t.drainFile() {
		_ = next.Close()
		return true, nil
	}

	if files := t.sidecarFiles.Load(); files != nil {
		drained := files.drained
		if rotated != nil {
			var statErr error
			drained, statErr = t.file.Stat()
			if statErr != nil {
				t.log.Debugf("stat drained file %s: %v", t.filepath, statErr)
			}
		}
		// Publish before closing the old descriptor and releasing its inode.
		t.sidecarFiles.Store(&sidecarFileIdentities{current: info, drained: drained})
	}

	// Keep the multiline buffer across the switch. A writer can rotate
	// in the middle of a record.
	t.closeFile()
	t.file = next
	t.reader.SetReader(next)
	t.fileInfo = info
	t.offset = 0 // a newly opened file starts at byte zero
	t.partialReplayOffset = 0
	t.multilineOffset = 0
	t.failedFeedOffset = nil
	t.inode, t.recordKey = openfile.FileIdentity(t.filepath, info)
	t.emptyReadSleep = 0
	t.log.Infof("reopened file %s, offset reset to 0", t.filepath)
	rotateCounter.WithLabelValues(t.config.source).Inc()
	return false, nil
}

func (t *Single) forwardMessage(ctx context.Context) {
	checkTicker := time.NewTicker(checkInterval)
	defer checkTicker.Stop()

	defer t.handleContextCancellation()

	for {
		select {
		case <-ctx.Done():
			return
		case newOpts := <-t.updates.pending:
			t.handleConfigUpdate(newOpts)
		case <-checkTicker.C:
			if t.handleFileCheck() {
				return
			}
		default:
			if t.handleFileRead() {
				return
			}
		}
	}
}

func (t *Single) handleContextCancellation() {
	defer t.flushCache()
	if ctx := t.config.sidecarCtx; ctx != nil && ctx.Err() == nil {
		// Rotation may happen just before the application exits.
		if current, err := os.Stat(t.filepath); err == nil && t.isRotated(current) {
			stop, err := t.reopen(current)
			if err != nil {
				t.log.Warnf("open rotated file during shutdown: %v", err)
			}
			if stop {
				return
			}
		}
	}
	t.drainFile()
	t.log.Infof("context canceled, exiting forwardMessage for file: %s, source: %s", t.filepath, t.config.source)
}

func (t *Single) drainFile() bool {
	if ctx := t.config.sidecarCtx; ctx != nil {
		// A live sidecar can wait for backpressure to clear during rotation.
		// Its runner cancels the context when the shutdown deadline expires.
		return t.readToEOF(ctx)
	}
	ctx, cancel := context.WithTimeout(context.Background(), maxDrainDuration)
	defer cancel()
	return t.readToEOF(ctx)
}

func (t *Single) handleConfigUpdate(newOpts []Option) {
	t.log.Debugf("received options update for file: %s", t.filepath)
	t.flushCache()
	if err := t.applyOptions(newOpts); err != nil {
		t.log.Warnf("failed to apply new options for file %s: %s", t.filepath, err)
	} else {
		t.reader.SetLineSeparator(t.lineSeparator())
		t.log.Infof("new options applied successfully for file: %s, source: %s", t.filepath, t.config.source)
	}
}

func (t *Single) handleFileCheck() bool {
	current, err := os.Stat(t.filepath)
	if err == nil && t.isRotated(current) {
		var shouldExit bool
		shouldExit, err = t.reopen(current)
		if err == nil {
			return shouldExit
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.log.Debugf("check rotation for %s: %s", t.filepath, err)
	}

	timeout := t.config.ignoreDeadLog
	if timeout <= 0 || (current != nil && time.Since(current.ModTime()) <= timeout) {
		return false
	}
	if err != nil {
		// While the path is missing or the replacement can't be opened,
		// the writer can still append to our descriptor.
		info, statErr := t.file.Stat()
		if statErr != nil {
			t.log.Warnf("stat open file %s: %s", t.filepath, statErr)
			return true
		}
		if time.Since(info.ModTime()) <= timeout {
			return false
		}
	}

	t.log.Infof("file %s has been inactive for longer than %s, exiting", t.filepath, timeout)
	return true
}

func (t *Single) handleFileRead() bool {
	if err := t.readOnce(); err != nil {
		if errors.Is(err, reader.ErrReadEmpty) {
			return t.handleEmptyRead()
		}

		t.log.Warnf("failed to read data from file %s, error: %s", t.filepath, err)
		// 如果是文件读取错误，尝试重新打开文件
		if t.shouldRetryRead(err) {
			t.log.Debugf("attempting to recover from read error for file: %s", t.filepath)
			if _, reopenErr := t.reopen(nil); reopenErr != nil {
				t.log.Errorf("failed to reopen file %s after read error: %s", t.filepath, reopenErr)
				return true
			}
		}
		t.flushCache()
		time.Sleep(defaultSleepDuration)
	}
	return false
}

// handleEmptyRead runs when the current file descriptor is at EOF. That is the
// moment the old file is fully drained, so check for rotation right away
// instead of waiting for the next checkTicker tick: if the path now points to
// a new file, switch to it without sleeping. Otherwise sleep with a short
// backoff. Sleeping a fixed 3 s here let docker json-file rotate two or more
// times in between, and reopen() then jumped to the newest file, silently
// skipping every file created and rotated away during the sleep.
func (t *Single) handleEmptyRead() (shouldExit bool) {
	if current, err := os.Stat(t.filepath); err == nil && t.isRotated(current) {
		shouldExit, err := t.reopen(current)
		if err == nil {
			return shouldExit
		}
		t.log.Debugf("retry opening rotated file %s: %s", t.filepath, err)
	}

	t.flushIdleMultiline()

	if t.emptyReadSleep < minEmptyReadSleep {
		t.emptyReadSleep = minEmptyReadSleep
	} else if t.emptyReadSleep < maxEmptyReadSleep {
		t.emptyReadSleep *= 2
		if t.emptyReadSleep > maxEmptyReadSleep {
			t.emptyReadSleep = maxEmptyReadSleep
		}
	}
	time.Sleep(t.emptyReadSleep)
	return false
}

func (t *Single) isRotated(current os.FileInfo) bool {
	return !os.SameFile(current, t.fileInfo) || current.Size() < t.offset
}

func (t *Single) readToEOF(ctx context.Context) (shouldExit bool) {
	t.log.Infof("file %s has been rotated or removed, current offset %d, reading to EOF", t.filepath, t.offset)
	for {
		select {
		case <-ctx.Done():
			t.log.Debugf("read to EOF interrupted for %s: %v", t.filepath, ctx.Err())
			return true

		case <-datakit.Exit.Wait():
			t.log.Debugf("global exit signal received during readToEOF for file %s", t.filepath)
			return true

		default:
			if err := t.readOnce(); err != nil {
				if errors.Is(err, reader.ErrReadEmpty) {
					t.log.Infof("finished reading to EOF for file %s, reason: empty read", t.filepath)
					return false
				}

				t.log.Warnf("read to EOF error for file %s: %s", t.filepath, err)
				return false
			}
		}
	}
}

func (t *Single) readOnce() error {
	resumeOffset := t.resumeOffset()
	blockOffset := t.offset - int64(t.reader.PendingBytes())
	block, readNum, err := t.reader.ReadLineBlock()
	if err != nil {
		return err
	}

	t.emptyReadSleep = 0

	t.process(block, blockOffset, resumeOffset)
	t.offset += int64(readNum)
	t.flushIdleMultiline()
	t.log.Debugf("read %d bytes from file %s, offset %d", readNum, t.filepath, t.offset)
	return nil
}

func (t *Single) process(block []byte, blockOffset, resumeOffset int64) {
	var pending [][]byte
	mode := t.config.mode
	offset := blockOffset
	sep := t.lineSeparator()
	separatorWidth := int64(sep.Width())

	fragmentLimit := int64(reader.DefaultMaxLineLength)
	if t.config.maxMultilineLength > 0 {
		fragmentLimit = min(fragmentLimit, t.config.maxMultilineLength)
	}

	emit := func(raw []byte, start int64, partial bool) {
		text, err := t.decode(raw)
		if err != nil {
			decodeErrorCounter.WithLabelValues(t.config.source, t.config.characterEncoding, err.Error()).Inc()
		}
		text = removeAnsiEscapeCodes(text, t.config.removeAnsiEscapeCodes)
		if partial {
			// A size split is an output boundary, not a newline in the input.
			if t.multiline != nil {
				if previous := t.multiline.EndRecord(); len(previous) != 0 {
					pending = append(pending, previous)
				}
			}
			fragmentSplitCounter.Inc()
		} else {
			text = t.processMultiline(multiline.TrimRightSpace(text), start)
		}
		if len(text) != 0 {
			pending = append(pending, text)
		}
	}

	split := func(raw []byte, start int64) []byte {
		n := t.decoder.CompletePrefix(raw)
		if n != 0 {
			emit(raw[:n], start, true)
		}
		return bytes.Clone(raw[n:])
	}

	for _, line := range sep.Split(block) {
		lineOffset := offset
		offset += int64(len(line)) + separatorWidth
		if len(line) == 0 {
			continue
		}

		var msg textparser.LogMessage
		var err error

		switch mode {
		case FileMode:
			err = textparser.ParseFileText(line, &msg)
		case DockerJSONLogMode:
			err = textparser.ParseDockerJSONLog(line, &msg)
		case CriLogdMode:
			err = textparser.ParseCRILog(line, &msg)
		default:
			err = textparser.ParseFileText(line, &msg)
		}
		if err != nil {
			t.log.Warnf("parse log failed %s", err)
			parseFailCounter.WithLabelValues(t.config.source, t.config.mode.String()).Inc()
			continue
		}

		fragments := &t.stdoutFragments
		if msg.Stream == textparser.Stderr {
			fragments = &t.stderrFragments
		}
		// Keep runtime fragments intact. Flush the preceding segment before
		// appending a fragment that would exceed the line or delivery budget.
		if len(*fragments) != 0 && int64(len(*fragments))+int64(len(msg.Log)) > fragmentLimit {
			*fragments = split(*fragments, t.partialReplayOffset)
		}

		if t.hasPartialFragments() {
			lineOffset = t.partialReplayOffset
		}
		if msg.IsPartial && int64(len(*fragments))+int64(len(msg.Log)) <= fragmentLimit {
			t.partialReplayOffset = lineOffset
			*fragments = append(*fragments, msg.Log...)
			continue
		}

		text := msg.Log
		if len(*fragments) != 0 {
			text = append(*fragments, text...)
			*fragments = nil
		}
		if msg.IsPartial {
			t.partialReplayOffset = lineOffset
			*fragments = split(text, lineOffset)
		} else {
			emit(text, lineOffset, false)
		}
	}

	t.feed(pending, resumeOffset)
}

func (t *Single) feed(pending [][]byte, resumeOffset int64) {
	var accepted bool
	// 转发到远程
	if t.config.forwardFunc != nil {
		accepted = t.feedToRemote(pending)
	} else {
		accepted = t.feedToIO(pending)
	}
	if !accepted && t.failedFeedOffset == nil {
		t.failedFeedOffset = &resumeOffset
	}
}

func (t *Single) feedToRemote(pending [][]byte) bool {
	accepted := true
	for _, text := range pending {
		t.readLines++
		fields := map[string]interface{}{
			"filepath":            t.filepath,
			"log_read_lines":      t.readLines,
			constants.FieldStatus: pipeline.DefaultStatus,
		}

		if t.config.enableDebugFields {
			fields["log_read_offset"] = t.offset
			fields["log_file_inode"] = t.inode
		}

		err := t.config.forwardFunc(t.filepath, string(text), fields)
		if err != nil {
			if t.config.sidecarCtx != nil && t.config.sidecarCtx.Err() != nil {
				return false
			}
			accepted = false
			t.log.Warnf("failed to forward text from file %s, error: %s", t.filepath, err)
		}
	}
	return accepted
}

const (
	// LogTimeStep 日志时间步长，用于确保日志顺序.
	LogTimeStep = time.Microsecond // 1us
)

func (t *Single) feedToIO(pending [][]byte) bool {
	var (
		points  = make([]*point.Point, 0, len(pending))
		opts    = append(point.DefaultLoggingOptions(), point.WithPrecheck(false))
		timeNow = ntp.Now().Add(-time.Duration(len(pending)) * LogTimeStep)
	)

	for i, cnt := range pending {
		t.readLines++

		conversion := jsonfields.Conversion{}
		if t.config.jsonAsFields {
			conversion = jsonfields.Convert(cnt)
		}

		kvs := make(point.KVs, 0, len(t.extraTags)+4)
		if !conversion.Converted {
			kvs = kvs.Add(constants.FieldMessage, string(cnt))
		}

		if t.shouldAddField("filepath") {
			kvs = kvs.Add("filepath", t.filepath)
		}
		if t.shouldAddField("log_read_lines") {
			kvs = kvs.Add("log_read_lines", t.readLines)
		}
		if t.shouldAddField(constants.FieldStatus) {
			kvs = kvs.AddTag(constants.FieldStatus, constants.DefaultStatus)
		}

		if t.shouldAddField("inside_filepath") && t.insideFilepath != "" {
			kvs = kvs.Add("inside_filepath", t.insideFilepath)
		}

		for key, value := range t.extraTags {
			kvs = kvs.AddTag(key, value)
		}

		if t.config.enableDebugFields {
			kvs = kvs.Add("log_read_offset", t.offset)
			kvs = kvs.Add("log_file_inode", t.inode)
		}
		if conversion.Converted {
			kvs = conversion.Apply(kvs)
		}

		// only the message field is present, with no match in the whitelist
		// discard this data
		if !conversion.Converted && len(kvs) == 1 {
			discardCounter.WithLabelValues(t.config.source).Inc()
			continue
		}

		pt := point.NewPoint(t.config.source, kvs, opts...)

		// 此处设置每条日志的时间差为 1us, 这样日志查看器中的日志显示顺序跟当前的采集顺序就保持一致了.
		// 此处如果这批日志的时间戳都一样, 在查看器中看到日志将可能随机展示(因为查看器默认按照 point 的
		// 时间戳来倒排显示)
		// 注意, 此处这个时间还是可以在后续的 pipeline 被改写.
		pt.SetTime(timeNow.Add(time.Duration(i) * LogTimeStep))

		points = append(points, pt)
	}

	if len(points) == 0 {
		return true
	}

	if err := t.config.feedLogs(t.feedName, points); err != nil {
		t.log.Errorf("feed %d points failed: %s, logging block-mode off, ignored", len(points), err)
		return false
	}
	return true
}

func (t *Single) flushIdleMultiline() {
	if t.multiline != nil && time.Since(t.multilineWritten) >= checkInterval {
		t.flushCache()
	}
}

func (t *Single) flushCache() {
	if t.multiline != nil && t.multiline.BuffLength() > 0 {
		resumeOffset := t.resumeOffset()
		text := t.multiline.Flush()
		logstr := removeAnsiEscapeCodes(text, t.config.removeAnsiEscapeCodes)
		t.feed([][]byte{logstr}, resumeOffset)
	}
}

func (t *Single) shouldAddField(name string) bool {
	if len(t.config.fieldWhitelist) == 0 {
		return true
	}

	for _, key := range t.config.fieldWhitelist {
		if key == name {
			return true
		}
	}
	return false
}

func (t *Single) decode(text []byte) ([]byte, error) {
	if t.decoder == nil {
		return text, nil
	}
	return t.decoder.Bytes(text)
}

func (t *Single) processMultiline(text []byte, offset int64) []byte {
	if !t.config.enableMultiline || t.multiline == nil {
		return text
	}
	wasEmpty := t.multiline.BuffLength() == 0
	res, state := t.multiline.ProcessLine(text)
	if state == multiline.NewMultiline || (wasEmpty && state == multiline.Written) {
		t.multilineOffset = offset
	} else if state == multiline.Written {
		// A continuation can start on disk before the multiline header.
		t.multilineOffset = min(t.multilineOffset, offset)
	}
	if len(text) > 0 && (state == multiline.NewMultiline || state == multiline.Written) {
		t.multilineWritten = time.Now()
	}
	if state == multiline.FlushPartial {
		multilineCounter.WithLabelValues(t.config.source, state.String()).Inc()
	}
	return res
}

func (t *Single) shouldRetryRead(err error) bool {
	if err == nil {
		return false
	}

	// 检查重试次数
	if atomic.LoadInt32(&t.retryCount) >= maxRetryAttempts {
		t.log.Warnf("max retry attempts reached for file %s", t.filepath)
		return false
	}

	// 检查文件是否仍然存在
	if !openfile.FileExists(t.filepath) {
		t.log.Debugf("file %s no longer exists, not retrying", t.filepath)
		return false
	}

	// 检查是否是临时性错误（如权限问题、文件被锁定等）
	if strings.Contains(err.Error(), "permission denied") ||
		strings.Contains(err.Error(), "access denied") ||
		strings.Contains(err.Error(), "file is locked") ||
		strings.Contains(err.Error(), "resource temporarily unavailable") {
		atomic.AddInt32(&t.retryCount, 1)
		return true
	}

	return false
}

func removeAnsiEscapeCodes(text []byte, run bool) []byte {
	if !run {
		return text
	}
	return ansi.Strip(text)
}
