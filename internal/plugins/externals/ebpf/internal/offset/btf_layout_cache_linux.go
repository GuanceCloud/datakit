//go:build linux

package offset

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cilium/ebpf/btf"
	"golang.org/x/sys/unix"
)

type kernelLayout struct {
	source       *BTFSource
	loadErr      error
	guess        map[string]uint64
	missing      []string
	guessErr     error
	http         *OffsetHTTPFlowC
	httpErr      error
	conntrack    *OffsetConntrackC
	conntrackErr error
	seq          *OffsetTCPSeqC
	seqErr       error
	diagnostics  map[string]uint64
}

// Retain offsets, never the BTF type graph. Returned pointers/maps are copies.
// File fingerprints cover replacement and higher-priority candidate changes.
type kernelLayoutCache struct {
	sync.Mutex
	key    string
	at     time.Time
	result *kernelLayout
	load   func() (*btf.Spec, *BTFSource, error)
}

var kernelLayouts = kernelLayoutCache{load: LoadKernelBTF}

func cachedKernelLayout() *kernelLayout {
	return kernelLayouts.get(kernelLayoutKey(), time.Now())
}
func (c *kernelLayoutCache) get(key string, now time.Time) *kernelLayout {
	c.Lock()
	defer c.Unlock()
	if c.result != nil && c.key == key && (c.result.loadErr == nil || now.Sub(c.at) < 10*time.Second) {
		return c.result
	}
	spec, source, err := c.load()
	result := &kernelLayout{source: cloneBTFSource(source), loadErr: err}
	if err == nil {
		result.guess, result.missing, result.guessErr = getKernelOffsetsFromSpecPartial(spec)
		result.http, result.httpErr = getHTTPFlowOffsetFromSpec(spec)
		result.conntrack, result.conntrackErr = getConntrackOffsetFromSpec(spec)
		result.seq, result.seqErr = getTCPSeqOffsetFromSpec(spec)
		result.diagnostics = make(map[string]uint64, len(diagnosticOffsetFields))
		for _, field := range diagnosticOffsetFields {
			result.diagnostics[field.name] = diagnosticFieldOffset(spec, field.owner, field.field)
		}
	}
	c.key, c.at, c.result = key, now, result
	return result
}

func kernelLayoutKey() string {
	settings := os.Getenv(DisableKernelBTFEnv) + "\x00" + os.Getenv(KernelBTFPathEnv)
	if kernelBTFDisabled() {
		return settings
	}
	paths := kernelBTFCandidatePaths()
	if path := strings.TrimSpace(os.Getenv(KernelBTFPathEnv)); path != "" {
		paths = []string{path}
	}
	var key strings.Builder
	key.WriteString(settings)
	for _, path := range paths {
		key.WriteString("\x00" + path)
		var stat unix.Stat_t
		if err := unix.Stat(path, &stat); err != nil {
			key.WriteString("/missing")
			continue
		}
		fmt.Fprintf(&key, "/%d/%d/%d/%d/%d", stat.Dev, stat.Ino, stat.Size, stat.Mtim.Nano(), stat.Ctim.Nano())
	}
	return key.String()
}
func cloneBTFSource(source *BTFSource) *BTFSource {
	if source == nil {
		return nil
	}
	copy := *source
	return &copy
}
func cloneOffsets(input map[string]uint64) map[string]uint64 {
	output := make(map[string]uint64, len(input))
	for name, value := range input {
		output[name] = value
	}
	return output
}
