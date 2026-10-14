//go:build linux

package l7flow

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

func observeAPIFlowFailures(ctx context.Context, runtime *bpfutil.Runtime, tracer *Tracer) {
	mp, err := runtime.LookupMap("mp_apiflow_failures")
	if err != nil {
		log.Warn(err)
		return
	}
	lossMap, err := runtime.LookupMap("mp_apiflow_loss_epoch")
	if err != nil {
		log.Warn(err)
		return
	}
	reasons := []string{"args_full", "connections_full", "user_read", "output_failed", "tls_unbound", "tls_bytes", "vector_truncated", "stream_order", "connection_unobserved"}
	previous := make([]uint64, len(reasons))
	ticks := 0
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var zero uint32
			var epoch uint64
			if err := lossMap.Lookup(&zero, &epoch); err != nil {
				exporter.IncBPFMapObserveError("l7flow", "mp_apiflow_loss_epoch", "lookup")
			} else {
				tracer.observeKernelLoss(epoch)
			}
			for i, reason := range reasons {
				key := uint32(i)
				var value uint64
				if err := mp.Lookup(&key, &value); err != nil {
					exporter.IncBPFMapObserveError("l7flow", "mp_apiflow_failures", "lookup")
					continue
				}
				if value > previous[i] {
					exporter.AddBPFEventDrop("l7flow", "kernel", reason, value-previous[i])
					previous[i] = value
				}
			}
			if ticks++; ticks >= 30 {
				ticks = 0
				cleanupAPIThreads(runtime)
				cleanupAPIBindings(runtime)
			}
		}
	}
}

func cleanupAPIThreads(runtime *bpfutil.Runtime) {
	for _, name := range []string{"mp_connect_sk", "mp_socket_io_order", "mp_syscall_rw_arg", "mp_syscall_rw_v_arg", "bpfmap_syscall_sendfile_arg", "bpfmap_ssl_read_args", "bpfmap_ssl_set_fd_args", "bpfmap_bio_new_socket_args"} {
		mp, err := runtime.LookupMap(name)
		if err != nil {
			continue
		}
		var key uint64
		info, err := mp.Info()
		if err != nil {
			continue
		}
		value := make([]byte, info.ValueSize)
		var stale []uint64
		iter := mp.Iterate()
		for iter.Next(&key, unsafe.Pointer(&value[0])) {
			if !apiThreadAlive(key) {
				stale = append(stale, key)
			}
		}
		if err := iter.Err(); err != nil {
			log.Debug(err)
		}
		for _, key := range stale {
			if err := mp.Delete(&key); err != nil && err != ebpf.ErrKeyNotExist {
				log.Debug(err)
			}
		}
	}
}

func apiThreadAlive(key uint64) bool {
	root := os.Getenv("HOST_PROC")
	if root == "" {
		root = "/proc"
	}
	_, err := os.Stat(filepath.Join(root, strconv.FormatUint(key>>32, 10), "task", strconv.FormatUint(key&0xffffffff, 10)))
	return !os.IsNotExist(err)
}

func cleanupAPIBindings(runtime *bpfutil.Runtime) {
	type sslKey struct {
		Context uint64
		Pid     uint32
		Pad     uint32
	}
	for _, name := range []string{"bpfmap_ssl_ctx_sockfd", "bpfmap_ssl_bio_fd"} {
		mp, err := runtime.LookupMap(name)
		if err != nil {
			continue
		}
		info, err := mp.Info()
		if err != nil {
			continue
		}
		value := make([]byte, info.ValueSize)
		var key sslKey
		alive := map[uint32]bool{}
		var stale []sslKey
		iter := mp.Iterate()
		for iter.Next(&key, unsafe.Pointer(&value[0])) {
			exists, seen := alive[key.Pid]
			if !seen {
				exists = apiThreadAlive(uint64(key.Pid)<<32 | uint64(key.Pid))
				alive[key.Pid] = exists
			}
			if !exists {
				stale = append(stale, key)
			}
		}
		if err := iter.Err(); err != nil {
			log.Debug(err)
		}
		for _, key := range stale {
			if err := mp.Delete(&key); err != nil && err != ebpf.ErrKeyNotExist {
				log.Debug(err)
			}
		}
	}
}
