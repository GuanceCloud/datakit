//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cilium/ebpf"
	"github.com/vishvananda/netlink"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
	"golang.org/x/sys/unix"
)

type natPeer struct{ NatNS, SocketNS uint32 }
type namespaceFile struct {
	id   uint32
	file *os.File
}

func openNamespace(path string) (namespaceFile, error) {
	// Verify the opened namespace, but do not block if a configured proc portal
	// is replaced by a FIFO before open. NS_GET_NSTYPE still proves the type.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return namespaceFile{}, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err = unix.Fstat(int(file.Fd()), &st); err != nil {
		file.Close()
		return namespaceFile{}, err
	}
	kind, err := unix.IoctlRetInt(int(file.Fd()), unix.NS_GET_NSTYPE)
	if err != nil || kind != unix.CLONE_NEWNET {
		file.Close()
		return namespaceFile{}, fmt.Errorf("unverified network namespace: %v", err)
	}
	if st.Ino == 0 || st.Ino > uint64(^uint32(0)) {
		file.Close()
		return namespaceFile{}, fmt.Errorf("invalid namespace inode")
	}
	return namespaceFile{uint32(st.Ino), file}, nil
}
func procRoot() string {
	if root := os.Getenv("HOST_PROC"); root != "" {
		return root
	}
	return "/proc"
}
func namespaceFiles(ctx context.Context) ([]namespaceFile, error) {
	root := procRoot()
	namespaces, err := procwatch.SharedNamespaceCatalog().NamespacesWithRefresh(2 * time.Second)
	if err != nil {
		return nil, err
	}
	if len(namespaces) > 2048 {
		return nil, errors.New("namespace discovery limit exceeded")
	}
	return discoveredNamespaceFiles(ctx, root, namespaces, openNamespace)
}

func discoveredNamespaceFiles(ctx context.Context, root string, namespaces []procwatch.NetworkNamespace, open func(string) (namespaceFile, error)) ([]namespaceFile, error) {
	host, err := open(filepath.Join(root, "1/ns/net"))
	if err != nil {
		return nil, fmt.Errorf("host network namespace unavailable: %w", err)
	}
	files := []namespaceFile{host}
	seen := map[uint32]bool{host.id: true}
	for _, candidate := range namespaces {
		if ctx.Err() != nil {
			closeNamespaces(files)
			return nil, ctx.Err()
		}
		if seen[candidate.ID] {
			continue
		}
		ns, err := open(candidate.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
				// A cached representative can exit between discovery and open.
				// Keep the other verified namespaces; never clear every peer for it.
				exporter.IncBPFEventDrop(componentID, "namespace_discovery", "process_disappeared")
				continue
			}
			closeNamespaces(files)
			return nil, fmt.Errorf("open discovered namespace %d: %w", candidate.ID, err)
		}
		if ns.id != candidate.ID {
			ns.file.Close()
			exporter.IncBPFEventDrop(componentID, "namespace_discovery", "process_changed")
			continue
		}
		seen[ns.id] = true
		files = append(files, ns)
	}
	return files, nil
}

func closeNamespaces(files []namespaceFile) {
	for _, ns := range files {
		if err := ns.file.Close(); err != nil {
			log.Debugf("close namespace: %v", err)
		}
	}
}
func verifiedPeer(host, peer netlink.Link, hostID, peerID int) bool {
	return host.Type() == "veth" && peer.Type() == "veth" && hostID >= 0 && peerID >= 0 &&
		host.Attrs().NetNsID == peerID && peer.Attrs().NetNsID == hostID &&
		host.Attrs().ParentIndex == peer.Attrs().Index && peer.Attrs().ParentIndex == host.Attrs().Index
}
func discoverPeers(ctx context.Context, files []namespaceFile) (map[[16]byte]natPeer, error) {
	result := map[[16]byte]natPeer{}
	if len(files) == 0 {
		return result, nil
	}
	host := files[0]
	h, err := routeHandle(host)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	if err := h.SetSocketTimeout(100 * time.Millisecond); err != nil {
		return nil, err
	}
	links, err := h.LinkList()
	if err != nil {
		return nil, err
	}
	byIndex := map[int]netlink.Link{}
	for _, link := range links {
		byIndex[link.Attrs().Index] = link
	}
	deadline := time.Now().Add(2 * time.Second)
	for _, ns := range files[1:] {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("NAT topology discovery deadline exceeded")
		}
		peerID, err := h.GetNetNsIdByFd(int(ns.file.Fd()))
		if err != nil || peerID < 0 {
			continue
		}
		p, err := routeHandle(ns)
		if err != nil {
			continue
		}
		if err := p.SetSocketTimeout(100 * time.Millisecond); err != nil {
			p.Close()
			continue
		}
		// Link listing asks the kernel for the actual peer namespace ID. Do it
		// before querying the reverse ID, which may not have been allocated yet.
		peers, err := p.LinkList()
		if err != nil {
			p.Close()
			continue
		}
		hostID, err := p.GetNetNsIdByFd(int(host.file.Fd()))
		p.Close()
		if err != nil || hostID < 0 {
			continue
		}
		for _, peer := range peers {
			link := byIndex[peer.Attrs().ParentIndex]
			if link == nil || !verifiedPeer(link, peer, hostID, peerID) {
				continue
			}
			name := link.Attrs().Name
			if len(name) == 0 || len(name) >= 16 {
				continue
			}
			var key [16]byte
			copy(key[:], name)
			value := natPeer{host.id, ns.id}
			if old, ok := result[key]; ok && old != value {
				return nil, fmt.Errorf("ambiguous veth device %q", name)
			}
			if len(result) >= 4096 {
				return nil, fmt.Errorf("NAT veth map limit exceeded")
			}
			result[key] = value
		}
	}
	return result, nil
}

type peerTopology struct {
	signature   string
	refreshedAt time.Time
}

// Interface identities change when peers move, disappear or are replaced. The
// unchanged host link snapshot avoids walking all process namespaces every tick.
func hostPeerSignature(ctx context.Context) (string, error) {
	host, err := openNamespace(filepath.Join(procRoot(), "1/ns/net"))
	if err != nil {
		return "", err
	}
	defer closeNamespaces([]namespaceFile{host})
	handle, err := routeHandle(host)
	if err != nil {
		return "", err
	}
	defer handle.Close()
	if err := handle.SetSocketTimeout(100 * time.Millisecond); err != nil {
		return "", err
	}
	links, err := handle.LinkList()
	if err != nil {
		return "", err
	}
	rows := []string{strconv.FormatUint(uint64(host.id), 10)}
	for _, link := range links {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if link.Type() == "veth" {
			a := link.Attrs()
			rows = append(rows, fmt.Sprintf("%d/%d/%d/%s", a.Index, a.ParentIndex, a.NetNsID, a.Name))
		}
	}
	sort.Strings(rows)
	return strings.Join(rows, "\n"), nil
}
func (topology *peerTopology) refresh(ctx context.Context, mp *ebpf.Map) error {
	signature, err := hostPeerSignature(ctx)
	if err == nil && signature == topology.signature && time.Since(topology.refreshedAt) < 10*time.Second {
		return nil
	}
	peers := map[[16]byte]natPeer{}
	if err == nil {
		files, discoveryErr := namespaceFiles(ctx)
		if discoveryErr == nil {
			peers, discoveryErr = discoverPeers(ctx, files)
			closeNamespaces(files)
		}
		if discoveryErr == nil {
			confirmed, confirmErr := hostPeerSignature(ctx)
			if confirmErr != nil {
				discoveryErr = confirmErr
			} else if signature != confirmed {
				discoveryErr = fmt.Errorf("NAT topology changed during discovery")
			}
		}
		err = discoveryErr
	}
	if err != nil {
		peers = map[[16]byte]natPeer{}
		topology.signature = ""
	}
	if updateErr := applyPeers(mp, peers); updateErr != nil {
		topology.signature = ""
		return updateErr
	}
	if err == nil {
		topology.signature = signature
		topology.refreshedAt = time.Now()
	}
	return err
}
func refreshPeers(ctx context.Context, mp *ebpf.Map) error { return (&peerTopology{}).refresh(ctx, mp) }
func applyPeers(mp *ebpf.Map, peers map[[16]byte]natPeer) error {
	var key [16]byte
	var value natPeer
	remove := [][16]byte{}
	iter := mp.Iterate()
	visited := 0
	for iter.Next(&key, &value) {
		visited++
		if visited > 4096 {
			return fmt.Errorf("NAT peer iteration incomplete")
		}
		if next, ok := peers[key]; !ok || next != value {
			remove = append(remove, key)
		}
	}
	if err := iter.Err(); err != nil {
		return err
	}
	// Delete after iteration; deleting its current key can restart a HASH walk.
	for _, key := range remove {
		if err := mp.Delete(&key); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return err
		}
	}
	for key, value := range peers {
		if err := mp.Update(&key, &value, ebpf.UpdateAny); err != nil {
			return err
		}
	}
	return nil
}

var traceField = regexp.MustCompile(`field:([^;]+);\s*offset:(\d+);\s*size:(\d+);`)

func parseReceiveFormat(text string) ([]bpfutil.ConstantPatch, error) {
	values := map[string]uint64{}
	for _, match := range traceField.FindAllStringSubmatch(text, -1) {
		at, err := strconv.ParseUint(match[2], 10, 32)
		if err != nil {
			return nil, err
		}
		size, err := strconv.ParseUint(match[3], 10, 32)
		if err != nil {
			return nil, err
		}
		field := strings.TrimSpace(match[1])
		switch {
		case strings.HasSuffix(field, " skbaddr"):
			if size != uint64(strconv.IntSize/8) || at != 8 {
				return nil, fmt.Errorf("unverified native skb pointer")
			}
			values["offset_ct_rx_skb"] = at
		case field == "__data_loc char[] name":
			if size != 4 || at != uint64(12+strconv.IntSize/8) {
				return nil, fmt.Errorf("unverified dynamic interface name")
			}
			values["offset_ct_rx_name"] = at
		}
	}
	if len(values) != 2 {
		return nil, fmt.Errorf("receive tracepoint fields unavailable")
	}
	return []bpfutil.ConstantPatch{{Name: "offset_ct_rx_skb", Value: values["offset_ct_rx_skb"]}, {Name: "offset_ct_rx_name", Value: values["offset_ct_rx_name"]}}, nil
}
func receiveTracepointPatches() ([]bpfutil.ConstantPatch, error) {
	for _, root := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		text, err := bpfutil.ReadFileLimit(filepath.Join(root, "events/net/netif_receive_skb/format"), 64<<10)
		if err == nil {
			return parseReceiveFormat(string(text))
		}
	}
	return nil, fmt.Errorf("netif_receive_skb format unavailable")
}

func routeHandle(ns namespaceFile) (*netlink.Handle, error) {
	var handle *netlink.Handle
	err := inNamespace(ns, func() error { var err error; handle, err = netlink.NewHandle(unix.NETLINK_ROUTE); return err })
	if err != nil && handle != nil {
		handle.Close()
		handle = nil
	}
	return handle, err
}
