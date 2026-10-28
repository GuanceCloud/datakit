//go:build linux
// +build linux

package l4log

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/exp/slices"
	"golang.org/x/sys/unix"
)

type TCPSt string

const (
	TCPUnkown TCPSt  = ""
	TCPListen TCPSt  = "0A"
	NSUNKNOWN string = "unknown"
)

// Both network collectors use the same namespace snapshots. Tests may construct
// an isolated index without starting a watcher or touching the host.
type portListen struct {
	local  netrole.Listeners
	shared *netrole.Listeners
}

func (pr *portListen) listeners() *netrole.Listeners {
	if pr.shared != nil {
		return pr.shared
	}
	return &pr.local
}
func (pr *portListen) Update(ns string, rows []*tcpPortInf) bool {
	id, err := strconv.ParseUint(ns, 10, 32)
	if err != nil {
		return false
	}
	return pr.listeners().Update(uint32(id), rows, time.Now())
}
func (pr *portListen) Query(ns string, k *PMeta, v6 bool, local bool) conndirection {
	if !local || pr == nil {
		return directionUnknown
	}
	id, err := strconv.ParseUint(ns, 10, 32)
	addr, addrErr := netip.ParseAddr(k.SrcIP)
	if err == nil && addrErr == nil && addr.Is6() == v6 && pr.listeners().Match(uint32(id), addr, uint32(k.SrcPort)) {
		return directionIncoming
	}
	return directionUnknown
}

type nicInfo struct {
	err              error
	inf              []*NICInfo
	hostNet, allowLo bool
	includeVirtual   bool
}

type linkAttrsSnapshot struct {
	parentIndex int
	netnsID     int
}

func newNicInf(hostNet, allowLo, includeVirtual bool) *nicInfo {
	return &nicInfo{
		hostNet:        hostNet,
		allowLo:        allowLo,
		includeVirtual: includeVirtual,
	}
}

func (inf *nicInfo) _nicInfo() {
	var vifaces map[string]struct{}
	var errVi error
	if inf.hostNet {
		vifaces, errVi = virtualInterfaces()
		if errVi != nil {
			log.Errorf("get virtual interface info failed %s", errVi.Error())
		}
	}

	linkAttrs, errLinkAttrs := currentLinkAttrs()
	if errLinkAttrs != nil {
		log.Debugf("get link attrs info failed: %s", errLinkAttrs)
	}

	var netifaces []net.Interface
	netifaces, inf.err = net.Interfaces()
	if inf.err != nil {
		inf.err = fmt.Errorf("get net interfaces: %w", inf.err)
		return
	}

	for _, v := range netifaces {
		if v.Flags&0b1 != net.FlagUp {
			continue
		}

		ifIndex := v.Index
		ifLink := 0
		netnsID := -1
		if attr, ok := linkAttrs[v.Name]; ok {
			ifLink = attr.parentIndex
			netnsID = attr.netnsID
		}
		if ifLink == 0 {
			if fallbackIfLink, err := readIfLink(v.Name); err != nil {
				log.Debugf("read iflink for %s failed: %s", v.Name, err)
			} else {
				ifLink = fallbackIfLink
			}
		}

		mac := v.HardwareAddr.String()
		var lo bool
		if v.Flags&0b100 == net.FlagLoopback {
			lo = true
		}

		var vIface bool
		if _, ok := vifaces[v.Name]; ok {
			vIface = true
		}

		if !inf.hostNet {
			// only filter lo nic for containers
			if lo && !inf.allowLo {
				continue
			}
			vIface = true
		} else if vIface && !inf.includeVirtual {
			// host virtual nic only keep lo nic or not for host
			if !lo || !inf.allowLo {
				continue
			}
		}

		if errVi != nil {
			if strings.HasPrefix(v.Name, "veth") || strings.HasPrefix(v.Name, "cali") {
				// 容器的 veth 网卡不记录
				continue
			}
			if lo && !inf.allowLo {
				continue
			}
		}

		var ipnetLi []*net.IPNet
		addrs, _ := v.Addrs()
		for _, v := range addrs {
			if v, ok := v.(*net.IPNet); ok {
				ipnetLi = append(ipnetLi, v)
			}
		}
		// multiCAddr, _ := v.MulticastAddrs()
		inf.inf = append(inf.inf, &NICInfo{
			Index:      v.Index,
			IfIndex:    ifIndex,
			IfLink:     ifLink,
			NetNsID:    netnsID,
			MAC:        mac,
			Name:       v.Name,
			Addrs:      ipnetLi,
			VIface:     vIface,
			HostIface:  inf.hostNet,
			IsLoopback: lo,
			IsVirtual:  vIface,
		})
	}
}

func currentLinkAttrs() (map[string]linkAttrsSnapshot, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, err
	}

	result := make(map[string]linkAttrsSnapshot, len(links))
	for _, link := range links {
		if link == nil || link.Attrs() == nil || link.Attrs().Name == "" {
			continue
		}
		result[link.Attrs().Name] = linkAttrsSnapshot{
			parentIndex: link.Attrs().ParentIndex,
			netnsID:     link.Attrs().NetNsID,
		}
	}

	return result, nil
}

type nsInfo struct {
	nsstr   string
	err     [2]error
	portInf []*tcpPortInf

	listen map[struct {
		IP   string
		Port int
	}]struct{}
}

func newNsInf(nsstr string) *nsInfo {
	return &nsInfo{
		nsstr: nsstr,
		listen: make(map[struct {
			IP   string
			Port int
		}]struct{}),
	}
}

func (inf *nsInfo) portListenAt(pidPath string) bool {
	v4, v6 := filepath.Join(pidPath, "tcp"), filepath.Join(pidPath, "tcp6")

	inf.portInf = make([]*tcpPortInf, 0)
	clear(inf.listen)
	inf.err = [2]error{}
	if v, err := parseTCPStFromFile(v4, false, true); err != nil {
		inf.err[0] = err
	} else {
		for _, v := range v {
			k := struct {
				IP   string
				Port int
			}{v.IP, v.Port}
			if _, ok := inf.listen[k]; !ok {
				inf.listen[k] = struct{}{}
				inf.portInf = append(inf.portInf, v)
			}
		}
	}

	if v, err := parseTCPStFromFile(v6, true, true); err != nil {
		inf.err[1] = err
	} else {
		for _, v := range v {
			k := struct {
				IP   string
				Port int
			}{v.IP, v.Port}
			if _, ok := inf.listen[k]; !ok {
				inf.listen[k] = struct{}{}
				inf.portInf = append(inf.portInf, v)
			}
		}
	}

	return inf.err[0] == nil && (inf.err[1] == nil || errors.Is(inf.err[1], os.ErrNotExist))
}

type netnsHandle struct {
	hostNet   bool
	includeLo bool

	nsStr string
	netns netns.NsHandle
}

func newNetNsHandle(hostnet, includeLo bool, ns netns.NsHandle) *netnsHandle {
	return &netnsHandle{
		hostNet:   hostnet,
		includeLo: includeLo,
		nsStr:     NSInode(ns),
		netns:     ns,
	}
}

type tcpPortInf = netrole.TCPListener

type NICInfo struct {
	Index   int
	IfIndex int
	IfLink  int
	NetNsID int
	Name    string
	MAC     string
	Addrs   []*net.IPNet

	// MulticastAddrs []net.Addr

	HostIface  bool
	VIface     bool
	IsLoopback bool
	IsVirtual  bool
}

func (nns *netnsHandle) nicInfo() ([]*NICInfo, error) {
	return nns.nicInfoWithVirtual(false)
}

func (nns *netnsHandle) nicInfoWithVirtual(includeVirtual bool) ([]*NICInfo, error) {
	var errCall error
	inf := newNicInf(nns.hostNet, nns.includeLo, includeVirtual)

	errCall = CallWithNetNS(nns.netns, inf._nicInfo)

	switch {
	case errCall != nil:
		return nil, errCall
	case inf.err != nil:
		return nil, inf.err
	default:
		return inf.inf, nil
	}
}

func (nns *netnsHandle) close() {
	if nns.netns.IsOpen() {
		_ = nns.netns.Close()
	}
}

const procTCPReadBudget = 16 << 20

func parseTCPStFromFile(fp string, v6 bool, listenOnly bool) (ports []*tcpPortInf, err error) {
	f, err := bpfutil.OpenRegularFile(fp)
	if err != nil {
		exporter.ObserveFileRead("netlog", "proc_tcp", 0, "open")
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	bounded := &io.LimitedReader{R: f, N: procTCPReadBudget + 1}
	defer func() {
		reason := ""
		if errors.Is(err, bpfutil.ErrFileReadBudget) {
			reason = "budget"
		} else if err != nil {
			reason = "read"
		}
		exporter.ObserveFileRead("netlog", "proc_tcp", procTCPReadBudget+1-bounded.N, reason)
	}()
	ports, err = parseTCPStFromReader(bounded, v6, listenOnly)
	if bounded.N == 0 {
		return nil, bpfutil.ErrFileReadBudget
	}
	return ports, err
}

func parseTCPStFromReader(reader io.Reader, v6 bool, listenOnly bool) ([]*tcpPortInf, error) {
	var ports []*tcpPortInf
	scanner := bufio.NewScanner(reader)
	line := 0
	for scanner.Scan() {
		line++
		if line == 1 {
			continue
		}
		fields, ok := tcpStateByteFields(scanner.Bytes())
		if !ok || !tcpStateCodeValid(fields[3]) {
			return nil, fmt.Errorf("malformed proc TCP row %d", line)
		}

		// inet_diag normally filters in the kernel. Its procfs fallback must
		// skip established sockets before decoding IPs or allocating records.
		if listenOnly && (fields[3][0] != '0' || fields[3][1] != 'A') {
			continue
		}
		port, ok := parseTCPStFields([4]string{1: string(fields[1]), 3: string(fields[3])}, v6)
		if !ok {
			return nil, fmt.Errorf("malformed proc TCP endpoint on row %d", line)
		}
		if len(ports) >= 65536 {
			return nil, bpfutil.ErrFileReadBudget
		}
		ports = append(ports, port)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if line == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return ports, nil
}

// Byte slices borrow Scanner storage only until the next Scan. Only admitted
// listener fields are converted to strings; established rows allocate nothing.
func tcpStateByteFields(row []byte) (fields [4][]byte, ok bool) {
	for i := range fields {
		for len(row) > 0 && (row[0] == ' ' || row[0] == '\t') {
			row = row[1:]
		}
		end := 0
		for end < len(row) && row[end] != ' ' && row[end] != '\t' {
			end++
		}
		if end == 0 {
			return fields, false
		}
		fields[i], row = row[:end], row[end:]
	}
	return fields, true
}

func tcpStateCodeValid(state []byte) bool {
	if len(state) != 2 {
		return false
	}
	for _, c := range state {
		if (c < '0' || c > '9') && (c < 'A' || c > 'F') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Only the first four columns affect listener classification. Avoid allocating
// a []string for every unrelated established socket in the proc fallback.
func tcpStateFields(row string) (fields [4]string, ok bool) {
	for i := range fields {
		for len(row) > 0 && (row[0] == ' ' || row[0] == '\t') {
			row = row[1:]
		}
		end := 0
		for end < len(row) && row[end] != ' ' && row[end] != '\t' {
			end++
		}
		if end == 0 {
			return fields, false
		}
		fields[i], row = row[:end], row[end:]
	}
	return fields, true
}

func parseTCPSt(row string, v6 bool, listenOnly bool) (*tcpPortInf, bool) {
	fields, ok := tcpStateFields(row)
	if !ok || (listenOnly && fields[3] != string(TCPListen)) {
		return nil, false
	}
	return parseTCPStFields(fields, v6)
}

func parseTCPStFields(fields [4]string, v6 bool) (*tcpPortInf, bool) {
	address, port, ok := strings.Cut(fields[1], ":")
	addressSize := 8
	if v6 {
		addressSize = 32
	}
	if !ok || len(address) != addressSize || len(port) != 4 {
		return nil, false
	}
	raw, err := hex.DecodeString(address)
	if err != nil {
		return nil, false
	}
	portValue, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return nil, false
	}
	if v6 {
		for i := 0; i < 4; i++ {
			slices.Reverse(raw[i*4 : i*4+4])
		}
	} else {
		slices.Reverse(raw)
	}
	return &tcpPortInf{IP: net.IP(raw).String(), Port: int(portValue), V6: v6, St: fields[3]}, true
}

func NSInode(ns netns.NsHandle) string {
	if ns == -1 {
		return NSUNKNOWN
	}

	var s unix.Stat_t
	if err := unix.Fstat(int(ns), &s); err != nil {
		return NSUNKNOWN
	}

	return fmt.Sprintf("%d", s.Ino)
}

const vnicDevPath = "/sys/devices/virtual/net/"

func readIfLink(ifName string) (int, error) {
	switch {
	case ifName == "", ifName == ".", ifName == "..":
		return 0, fmt.Errorf("invalid interface name %q", ifName)
	case strings.ContainsRune(ifName, filepath.Separator):
		return 0, fmt.Errorf("invalid interface name %q", ifName)
	}

	//nolint:gosec // ifName is validated above and cannot escape /sys/class/net.
	cnt, err := bpfutil.ReadFileLimit(filepath.Join("/sys/class/net", ifName, "iflink"), 128)
	if err != nil {
		return 0, err
	}

	val := strings.TrimSpace(string(cnt))
	if val == "" {
		return 0, fmt.Errorf("empty iflink")
	}

	ifLink, err := strconv.Atoi(val)
	if err != nil {
		return 0, err
	}

	return ifLink, nil
}

func virtualInterfaces() (map[string]struct{}, error) {
	v, err := os.ReadDir(vnicDevPath)
	if err != nil {
		return nil, fmt.Errorf("read dir %s` failed: %w",
			vnicDevPath, err)
	}

	cardVirtual := make(map[string]struct{})
	for _, v := range v {
		if v.IsDir() {
			cardVirtual[v.Name()] = struct{}{}
		}
	}
	return cardVirtual, nil
}
