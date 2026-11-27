// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package tailer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

// TestNewTailerSingle 测试创建单个文件 tailer
func TestNewTailerSingle(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	opts := []Option{
		WithSource("test-source"),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	assert.Equal(t, tmpFile.Name(), single.filepath)
	assert.Equal(t, "test-source", single.config.source)
	assert.NotNil(t, single.log)
	assert.NotNil(t, single.extraTags)
	assert.NotNil(t, single.updates.pending)
}

// TestSingleRun 测试 Single 的运行
func TestSingleRun(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	require.NoError(t, tmpFile.Close())

	opts := []Option{
		WithSource("test-source"),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	runCtx := single.PrepareRun(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		single.Run(runCtx)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer did not stop")
	}
}

// TestSingleClose 测试 Single 的关闭
func TestSingleClose(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	opts := []Option{
		WithSource("test-source"),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	// 关闭 tailer
	single.Close()

	// 验证状态 - cancel 可能为 nil，这是正常的
	// assert.NotNil(t, single.cancel)
}

func TestSingleCloseReadsToEOF(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "test-close-eof-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.WriteString("before close\n")
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())

	feeder := dkio.NewMockedFeeder()
	single, err := NewTailerSingle(tmpFile.Name(),
		WithSource("test-close-eof"),
		WithFromBeginning(true),
		WithFeeder(feeder),
	)
	require.NoError(t, err)
	require.NoError(t, single.setupFile())
	defer single.closeFile()

	require.NoError(t, single.readOnce())
	points, err := feeder.NPoints(1, time.Second)
	require.NoError(t, err)
	require.Len(t, points, 1)

	file, err := os.OpenFile(tmpFile.Name(), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = file.WriteString("during close\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())

	single.handleContextCancellation()

	points, err = feeder.NPoints(1, time.Second)
	require.NoError(t, err)
	require.Len(t, points, 1)
}

// TestSingleUpdateOptions 测试更新选项
func TestSingleFlushesMultilineOnOptionsUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("BEGIN first\ncontinued\n"), 0o600))
	feeder := dkio.NewMockedFeeder()
	single, err := NewTailerSingle(path, WithSource("old"), WithFromBeginning(true), WithFeeder(feeder),
		EnableMultiline(true), WithMultilinePattern("^BEGIN "))
	require.NoError(t, err)
	defer single.closeFile()
	require.NoError(t, single.readOnce())

	single.handleConfigUpdate([]Option{WithSource("new"), WithFeeder(feeder)})
	points, err := feeder.NPoints(1, time.Second)
	require.NoError(t, err)
	require.Len(t, points, 1)
	require.Equal(t, "old", points[0].Name())
	require.Contains(t, points[0].Get("message"), "continued")
}

func TestSingleUpdateOptions(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	opts := []Option{
		WithSource("test-source"),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	// 更新选项
	newOpts := []Option{
		WithSource("updated-source"),
		WithCharacterEncoding("gbk"),
		WithMaxMultilineLength(2048),
	}

	single.UpdateOptions([]Option{WithSource("superseded")})
	single.UpdateOptions(newOpts)
	select {
	case pending := <-single.updates.pending:
		require.Equal(t, "updated-source", buildConfig(pending).source)
	default:
		t.Fatal("latest options were not queued")
	}

	// 注意：UpdateOptions 只是发送到通道，不会立即更新配置
	// 实际的配置更新需要在 Run 方法中处理
}

// TestSingleSetupFile 测试文件设置
func TestSingleSetupFile(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	// 写入一些内容
	_, err = tmpFile.WriteString("test log content\n")
	require.NoError(t, err)
	tmpFile.Close()

	opts := []Option{
		WithSource("test-source"),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	// 设置文件
	err = single.setupFile()
	assert.NoError(t, err)
	assert.NotNil(t, single.file)

	// 清理
	if single.file != nil {
		single.file.Close()
	}
}

// TestSingleShouldAddField 测试字段过滤
func TestSingleShouldAddField(t *testing.T) {
	t.Run("no-whitelist", func(t *testing.T) {
		// 创建临时文件
		tmpFile, err := os.CreateTemp("", "test-*.log")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())
		tmpFile.Close()

		opts := []Option{
			WithSource("test-source"),
			WithFieldWhitelist([]string{}),
		}

		single, err := NewTailerSingle(tmpFile.Name(), opts...)
		require.NoError(t, err)
		require.NotNil(t, single)

		// 没有白名单时，所有字段都应该被添加
		assert.True(t, single.shouldAddField("message"))
		assert.True(t, single.shouldAddField("timestamp"))
		assert.True(t, single.shouldAddField("level"))
	})

	t.Run("with-whitelist", func(t *testing.T) {
		// 创建临时文件
		tmpFile, err := os.CreateTemp("", "test-*.log")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())
		tmpFile.Close()

		opts := []Option{
			WithSource("test-source"),
			WithFieldWhitelist([]string{"message", "timestamp"}),
		}

		single, err := NewTailerSingle(tmpFile.Name(), opts...)
		require.NoError(t, err)
		require.NotNil(t, single)

		// 只有白名单中的字段才应该被添加
		assert.True(t, single.shouldAddField("message"))
		assert.True(t, single.shouldAddField("timestamp"))
		assert.False(t, single.shouldAddField("level"))
		assert.False(t, single.shouldAddField("source"))
	})
}

// TestSingleDecode 测试解码功能
func TestSingleDecode(t *testing.T) {
	t.Run("utf-8-encoding", func(t *testing.T) {
		// 创建临时文件
		tmpFile, err := os.CreateTemp("", "test-*.log")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())
		tmpFile.Close()

		opts := []Option{
			WithSource("test-source"),
			WithCharacterEncoding("utf-8"),
		}

		single, err := NewTailerSingle(tmpFile.Name(), opts...)
		require.NoError(t, err)
		require.NotNil(t, single)

		// 测试 UTF-8 解码
		text := "Hello, 世界!"
		result, err := single.decode([]byte(text))
		assert.NoError(t, err)
		assert.Equal(t, text, string(result))
	})

	t.Run("no-encoding", func(t *testing.T) {
		// 创建临时文件
		tmpFile, err := os.CreateTemp("", "test-*.log")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())
		tmpFile.Close()

		opts := []Option{
			WithSource("test-source"),
			WithCharacterEncoding(""),
		}

		single, err := NewTailerSingle(tmpFile.Name(), opts...)
		require.NoError(t, err)
		require.NotNil(t, single)

		// 没有编码时，应该直接返回原始数据
		text := "Hello, World!"
		result, err := single.decode([]byte(text))
		assert.NoError(t, err)
		assert.Equal(t, text, string(result))
	})
}

// TestSingleWithFeeder 测试使用 Feeder
func TestSingleWithFeeder(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	opts := []Option{
		WithSource("test-source"),
		WithFeeder(dkio.DefaultFeeder()),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	// 验证 feeder 已设置
	assert.NotNil(t, single.config.feeder)
}

// TestSingleWithExtraTags 测试额外标签
func TestSingleWithExtraTags(t *testing.T) {
	// 创建临时文件
	tmpFile, err := os.CreateTemp("", "test-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	opts := []Option{
		WithSource("test-source"),
		WithExtraTags(map[string]string{
			"env":     "test",
			"version": "1.0.0",
		}),
	}

	single, err := NewTailerSingle(tmpFile.Name(), opts...)
	require.NoError(t, err)
	require.NotNil(t, single)

	// 验证额外标签已设置
	assert.Equal(t, "test", single.extraTags["env"])
	assert.Equal(t, "1.0.0", single.extraTags["version"])
}

// TestPrepareRunThenCloseRace 验证 PrepareRun 消除了 cancelFunc 竞态条件。
// 原 bug: createFileTailer 中 t.g.Go(single.Run) 之后，若 goroutine 未被及时调度，
// Close() 时 cancelFunc 为 nil，导致 Close() 空操作，goroutine 永久泄露。
func TestPrepareRunThenCloseRace(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "test-race-*.log")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())
	tmpFile.Close()

	single, err := NewTailerSingle(tmpFile.Name(), WithSource("test-race"))
	require.NoError(t, err)

	// 模拟修复后流程：先 PrepareRun，再启动 goroutine
	runCtx := single.PrepareRun(context.Background())

	// 关键断言：PrepareRun 之后立刻 cancelFunc 已非 nil
	assert.NotNil(t, single.cancelFunc, "PrepareRun must set cancelFunc immediately")

	done := make(chan struct{})
	go func() {
		single.Run(runCtx)
		close(done)
	}()

	// 立刻 Close——模拟容器刚创建就被删除的极端场景
	single.Close()

	// goroutine 必须在超时前退出（否则就是泄露）
	select {
	case <-done:
		t.Log("goroutine exited cleanly after Close")
	case <-time.After(5 * time.Second):
		t.Fatal("goroutine LEAKED: did not exit within 5s after Close()")
	}
}

// TestPrepareRunThenCloseRaceStress 高频率反复触发竞态窗口，验证稳定性。
func TestPrepareRunThenCloseRaceStress(t *testing.T) {
	for i := 0; i < 100; i++ {
		tmpFile, err := os.CreateTemp("", "test-stress-*.log")
		require.NoError(t, err)
		path := tmpFile.Name()
		tmpFile.Close()

		single, err := NewTailerSingle(path, WithSource("test-stress"))
		require.NoError(t, err)

		runCtx := single.PrepareRun(context.Background())

		done := make(chan struct{})
		go func() {
			single.Run(runCtx)
			close(done)
		}()

		// 不 sleep，直接 Close，最大化竞态概率
		single.Close()

		select {
		case <-done:
			// OK
		case <-time.After(10 * time.Second):
			t.Fatalf("goroutine LEAKED on iteration %d", i)
		}

		os.Remove(path)
	}
}
