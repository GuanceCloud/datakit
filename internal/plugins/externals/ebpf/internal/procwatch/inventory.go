//go:build linux

package procwatch

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const processInventoryTTL = time.Second
const namespaceInventoryRefresh = 15 * time.Second

// Published PID slices are immutable; namespace, bootstrap and library
// discovery can reuse directory enumeration without borrowing process labels.
type processDirectory struct {
	mu   sync.Mutex
	root string
	at   time.Time
	pids []int
	err  error
}

var sharedProcesses processDirectory

func (d *processDirectory) snapshot(root string, now time.Time) ([]int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root == root && !d.at.IsZero() && now.Sub(d.at) < processInventoryTTL {
		return d.pids, d.err
	}
	pids, err := scanProcessDirectory(root)
	d.root, d.at, d.err = root, now, err
	if err != nil {
		d.pids = nil
		return nil, err
	}
	d.pids = pids
	return d.pids, nil
}

// Opening as a directory rejects replaced FIFOs before a blocking open.
func openProcDirectory(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// Numeric procfs entries are process directories. Read names without building
// and sorting a DirEntry for every PID; per-PID readers still validate access.
func scanProcessDirectory(root string) ([]int, error) {
	directory, err := openProcDirectory(root)
	if err != nil {
		return nil, err
	}
	defer directory.Close() //nolint:errcheck
	pids := make([]int, 0, 256)
	// Bound temporary names to one directory batch; the PID inventory itself
	// remains complete so large hosts are not silently excluded.
	for {
		names, err := directory.Readdirnames(256)
		if err != nil && err != io.EOF {
			return nil, err
		}
		for _, name := range names {
			if pid, err := strconv.Atoi(name); err == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
		if err == io.EOF {
			break
		}
	}
	sort.Ints(pids)
	return pids, nil
}

type NetworkNamespace struct {
	ID   uint32
	PID  int
	Path string
}

// One representative per namespace is checked every second. New PIDs are
// inspected immediately; a full recheck bounds discovery of a long-lived
// nonrepresentative process changing namespaces to 15 seconds. Consumers must
// verify the opened namespace inode: cached PIDs never prove identity.
type NamespaceCatalog struct {
	mu         sync.Mutex
	root       string
	at         time.Time
	fullAt     time.Time
	known      map[int]uint32
	current    map[int]uint32
	namespaces []NetworkNamespace
	directory  *processDirectory
	stat       func(string) (uint32, error)
}

func NewNamespaceCatalog() *NamespaceCatalog {
	return &NamespaceCatalog{directory: &sharedProcesses, stat: networkNamespaceID}
}

var sharedNamespaces = NewNamespaceCatalog()

// Reuse PID enumeration and namespace verification across independent plugins.
func SharedNamespaceCatalog() *NamespaceCatalog { return sharedNamespaces }
func (c *NamespaceCatalog) NamespacesWithRefresh(refresh time.Duration) ([]NetworkNamespace, error) {
	return c.snapshot(HostProc(), time.Now(), refresh)
}

func networkNamespaceID(path string) (uint32, error) {
	var info unix.Stat_t
	if err := unix.Stat(path, &info); err != nil {
		return 0, err
	}
	return uint32(info.Ino), nil
}

func (c *NamespaceCatalog) Namespaces() ([]NetworkNamespace, error) {
	return c.snapshot(HostProc(), time.Now())
}
func (c *NamespaceCatalog) snapshot(root string, now time.Time, refresh ...time.Duration) ([]NetworkNamespace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pids, err := c.directory.snapshot(root, now)
	if err != nil {
		return nil, err
	}
	if c.root != root {
		c.root = root
		c.known = map[int]uint32{}
		c.current = map[int]uint32{}
		c.fullAt = time.Time{}
		c.at = time.Time{}
	}
	if !c.at.IsZero() && now.Sub(c.at) < processInventoryTTL {
		return append([]NetworkNamespace(nil), c.namespaces...), nil
	}
	if len(c.known) > 4*len(pids)+1024 {
		// Release an old PID spike instead of retaining its hash capacity forever.
		c.known = map[int]uint32{}
		c.current = map[int]uint32{}
		c.fullAt = time.Time{}
	}
	interval := namespaceInventoryRefresh
	if len(refresh) > 0 && refresh[0] > 0 {
		interval = min(interval, refresh[0])
	}
	full := c.fullAt.IsZero() || now.Sub(c.fullAt) >= interval
	members := make(map[uint32][]int)
	if c.current == nil {
		c.current = make(map[int]uint32, len(pids))
	} else {
		clear(c.current)
	}
	current := c.current
	for _, pid := range pids {
		ns, exists := c.known[pid]
		if full || !exists {
			ns, _, err = c.processNamespace(filepath.Join(root, strconv.Itoa(pid)))
			if err != nil {
				continue
			}
		}
		current[pid] = ns
		members[ns] = append(members[ns], pid)
	}
	c.known, c.current = current, c.known
	result := make([]NetworkNamespace, 0, len(members)+1)
	selfPath := filepath.Join(root, "self/ns/net")
	host, _ := c.stat(selfPath)
	if host != 0 {
		result = append(result, NetworkNamespace{ID: host, Path: selfPath})
	}
	for ns, pids := range members {
		if ns == host {
			continue
		}
		for _, pid := range pids {
			actual, path, statErr := c.processNamespace(filepath.Join(root, strconv.Itoa(pid)))
			if statErr != nil {
				delete(c.known, pid)
				continue
			}
			if actual != ns {
				// Retry this PID in the next generation without assigning its new
				// namespace to an existing listener or connection.
				delete(c.known, pid)
				continue
			}
			result = append(result, NetworkNamespace{ID: ns, PID: pid, Path: path})
			break
		}
	}
	// Keep host first, then a stable admission order instead of Go map order.
	start := 0
	if host != 0 {
		start = 1
	}
	sort.Slice(result[start:], func(i, j int) bool { return result[start+i].ID < result[start+j].ID })
	c.namespaces = result
	c.at = now
	if full {
		c.fullAt = now
	}
	return append([]NetworkNamespace(nil), result...), nil
}

func (c *NamespaceCatalog) processNamespace(pidPath string) (uint32, string, error) {
	path := filepath.Join(pidPath, "ns/net")
	id, err := c.stat(path)
	if err == nil && id != 0 {
		return id, path, nil
	}
	for _, thread := range liveThreadProcPaths(pidPath) {
		candidate := filepath.Join(thread, "ns/net")
		if actual, readErr := c.stat(candidate); readErr == nil && actual != 0 {
			return actual, candidate, nil
		}
	}
	return id, path, err
}
