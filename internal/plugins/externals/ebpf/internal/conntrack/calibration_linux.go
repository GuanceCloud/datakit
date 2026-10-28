//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"sort"
	"syscall"
	"time"

	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

type ctIdentity struct {
	Origin originTupleKey
	Target [4]uint32
	Port   uint16
}

func recordIdentity(record natRecord) ctIdentity {
	key := record.Origin
	if record.Kind == 1 {
		key = ownerKey(record)
	}
	return ctIdentity{key, record.Target, record.Port}
}

// Enter on a dedicated thread. A failed restore leaves that thread locked so
// Go discards it on goroutine exit instead of scheduling unrelated work there.
func inNamespace(ns namespaceFile, fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		original, err := netns.Get()
		if err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		if err := netns.Set(netns.NsHandle(ns.file.Fd())); err != nil {
			original.Close()
			runtime.UnlockOSThread()
			done <- err
			return
		}
		workErr := fn()
		restoreErr := netns.Set(original)
		closeErr := original.Close()
		if restoreErr != nil {
			done <- fmt.Errorf("restore namespace: %w", restoreErr)
			return
		}
		runtime.UnlockOSThread()
		if workErr != nil {
			done <- workErr
		} else {
			done <- closeErr
		}
	}()
	return <-done
}
func dumpConntrack(ctx context.Context, ns namespaceFile) (map[ctIdentity]bool, uint64, error) {
	started := monotonicNS()
	fd := -1
	err := inNamespace(ns, func() error {
		var err error
		fd, err = unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.NETLINK_NETFILTER)
		if err != nil {
			return err
		}
		return unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK})
	})
	if fd >= 0 {
		defer unix.Close(fd)
	}
	if err != nil {
		return nil, started, err
	}
	request := make([]byte, 20)
	binary.LittleEndian.PutUint32(request, 20)
	binary.LittleEndian.PutUint16(request[4:], 0x101) // NFNL_SUBSYS_CTNETLINK / IPCTNL_MSG_CT_GET
	binary.LittleEndian.PutUint16(request[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	binary.LittleEndian.PutUint32(request[8:], 1)
	request[16] = unix.AF_UNSPEC
	if err := unix.Sendto(fd, request, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, started, err
	}
	live := map[ctIdentity]bool{}
	buffer := make([]byte, 65536)
	deadline := time.Now().Add(250 * time.Millisecond)
	bytes, entries := 0, 0
	for {
		if ctx.Err() != nil {
			return nil, started, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, started, fmt.Errorf("conntrack dump deadline exceeded")
		}
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(poll, 20); err != nil && err != unix.EINTR {
			return nil, started, err
		}
		if poll[0].Revents&unix.POLLIN == 0 {
			continue
		}
		n, _, flags, from, err := unix.Recvmsg(fd, buffer, nil, 0)
		if err != nil {
			if err == unix.EAGAIN || err == unix.EINTR {
				continue
			}
			return nil, started, err
		}
		sender, ok := from.(*unix.SockaddrNetlink)
		if !ok || sender.Pid != 0 || flags&unix.MSG_TRUNC != 0 {
			return nil, started, fmt.Errorf("unverified or truncated conntrack dump")
		}
		bytes += n
		if bytes > 16*1024*1024 {
			return nil, started, fmt.Errorf("conntrack dump byte limit exceeded")
		}
		messages, err := syscall.ParseNetlinkMessage(buffer[:n])
		if err != nil {
			return nil, started, err
		}
		for _, message := range messages {
			if message.Header.Seq != 1 || message.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
				return nil, started, fmt.Errorf("conntrack dump interrupted")
			}
			switch message.Header.Type {
			case unix.NLMSG_DONE:
				if len(message.Data) >= 4 && binary.LittleEndian.Uint32(message.Data) != 0 {
					return nil, started, fmt.Errorf("conntrack dump completion error")
				}
				return live, started, nil
			case unix.NLMSG_ERROR, unix.NLMSG_OVERRUN:
				return nil, started, fmt.Errorf("conntrack netlink error")
			default:
				if message.Header.Type != 0x100 {
					return nil, started, fmt.Errorf("unexpected conntrack netlink type")
				}
				entries++
				if entries > 65535 {
					return nil, started, fmt.Errorf("conntrack dump entry limit exceeded")
				}
				identities, relevant, err := parseConntrackIdentities(message.Data, ns.id)
				if err != nil {
					return nil, started, err
				}
				for i, identity := range identities {
					if relevant[i] {
						live[identity] = true
					}
				}
			}
		}
	}
}

type ctAttribute struct {
	kind uint16
	data []byte
}

func attributes(data []byte) ([]ctAttribute, error) {
	result := []ctAttribute{}
	for len(data) > 0 {
		if len(data) < 4 {
			return nil, fmt.Errorf("short conntrack attribute")
		}
		n := int(binary.LittleEndian.Uint16(data))
		kind := binary.LittleEndian.Uint16(data[2:]) & 0x3fff
		if n < 4 || n > len(data) {
			return nil, fmt.Errorf("invalid conntrack attribute length")
		}
		result = append(result, ctAttribute{kind, data[4:n]})
		aligned := (n + 3) &^ 3
		if aligned > len(data) {
			return nil, fmt.Errorf("truncated conntrack padding")
		}
		data = data[aligned:]
	}
	return result, nil
}

type ctTuple struct {
	src, dst     [4]uint32
	sport, dport uint16
	protocol     uint8
}

func parseCTTuple(data []byte, family uint16) (ctTuple, error) {
	var tuple ctTuple
	attrs, err := attributes(data)
	if err != nil {
		return tuple, err
	}
	seen := map[uint16]bool{}
	for _, attr := range attrs {
		if attr.kind != 1 && attr.kind != 2 {
			continue
		}
		if seen[attr.kind] {
			return tuple, fmt.Errorf("duplicate conntrack tuple container")
		}
		seen[attr.kind] = true
		nested, err := attributes(attr.data)
		if err != nil {
			return tuple, err
		}
		fields := map[uint16]bool{}
		for _, field := range nested {
			if fields[field.kind] {
				return tuple, fmt.Errorf("duplicate conntrack tuple field")
			}
			fields[field.kind] = true
			if attr.kind == 1 {
				target := &tuple.src
				if field.kind == 2 || field.kind == 4 {
					target = &tuple.dst
				}
				expected := 4
				if family == unix.AF_INET6 {
					expected = 16
				}
				if (family == unix.AF_INET && (field.kind == 1 || field.kind == 2)) || (family == unix.AF_INET6 && (field.kind == 3 || field.kind == 4)) {
					if len(field.data) != expected {
						return tuple, fmt.Errorf("invalid conntrack address")
					}
					if expected == 4 {
						target[3] = binary.LittleEndian.Uint32(field.data)
					} else {
						for i := 0; i < 4; i++ {
							target[i] = binary.LittleEndian.Uint32(field.data[i*4:])
						}
					}
				}
			} else {
				switch field.kind {
				case 1:
					if len(field.data) != 1 {
						return tuple, fmt.Errorf("invalid protocol")
					}
					tuple.protocol = field.data[0]
				case 2:
					if len(field.data) != 2 {
						return tuple, fmt.Errorf("invalid source port")
					}
					tuple.sport = binary.BigEndian.Uint16(field.data)
				case 3:
					if len(field.data) != 2 {
						return tuple, fmt.Errorf("invalid destination port")
					}
					tuple.dport = binary.BigEndian.Uint16(field.data)
				}
			}
		}
	}
	if !seen[1] || !seen[2] {
		return tuple, fmt.Errorf("incomplete conntrack tuple")
	}
	return tuple, nil
}
func parseConntrackIdentities(data []byte, ns uint32) ([2]ctIdentity, [2]bool, error) {
	var identities [2]ctIdentity
	var relevant [2]bool
	if len(data) < 4 {
		return identities, relevant, fmt.Errorf("short nfgenmsg")
	}
	family := uint16(data[0])
	if family != unix.AF_INET && family != unix.AF_INET6 {
		return identities, relevant, nil
	}
	attrs, err := attributes(data[4:])
	if err != nil {
		return identities, relevant, err
	}
	var origin, reply ctTuple
	seen := map[uint16]bool{}
	for _, attr := range attrs {
		if attr.kind != 1 && attr.kind != 2 {
			continue
		}
		if seen[attr.kind] {
			return identities, relevant, fmt.Errorf("duplicate conntrack tuple")
		}
		seen[attr.kind] = true
		tuple, err := parseCTTuple(attr.data, family)
		if err != nil {
			return identities, relevant, err
		}
		if attr.kind == 1 {
			origin = tuple
		} else {
			reply = tuple
		}
	}
	if !seen[1] || !seen[2] {
		return identities, relevant, fmt.Errorf("missing conntrack tuple")
	}
	if origin.protocol != unix.IPPROTO_TCP && origin.protocol != unix.IPPROTO_UDP {
		return identities, relevant, nil
	}
	if origin.protocol != reply.protocol || origin.sport == 0 || origin.dport == 0 || reply.sport == 0 || origin.src == [4]uint32{} || origin.dst == [4]uint32{} || reply.src == [4]uint32{} {
		return identities, relevant, fmt.Errorf("incomplete conntrack identity")
	}
	key := originTupleKey{SrcIP: origin.src, DstIP: origin.dst, SrcPort: origin.sport, DstPort: origin.dport, Family: family, Protocol: origin.protocol, NetNS: ns}
	identities[0] = ctIdentity{Origin: key, Target: reply.src, Port: reply.sport}
	relevant[0] = origin.dst != reply.src || origin.dport != reply.sport
	if origin.protocol == unix.IPPROTO_TCP && reply.dst != [4]uint32{} && reply.dport != 0 && (relevant[0] || origin.src != reply.dst || origin.sport != reply.dport) {
		key.SrcIP, key.DstIP, key.SrcPort, key.DstPort, key.Pad = reply.dst, reply.src, reply.dport, reply.sport, 1
		identities[1] = ctIdentity{Origin: key, Target: reply.src, Port: reply.sport}
		relevant[1] = true
	}
	// Zones intentionally merge only for absence checks: any matching live zone
	// prevents retirement. Dumps never infer a socket's unknown conntrack zone.
	return identities, relevant, nil
}

func (o *natObserver) calibrate(ctx context.Context, records []ownerSnapshot, refs map[originTupleKey]natRevision) (map[ctIdentity]bool, uint32, uint64) {
	wanted := map[uint32]bool{}
	for _, item := range records {
		wanted[item.record.Origin.NetNS] = true
	}
	var key originTupleKey
	var index replyTupleValue
	iter := o.index.Iterate()
	count := 0
	deadline := time.Now().Add(scanBudget)
	for iter.Next(&key, &index) {
		count++
		if count > int(o.index.MaxEntries()) || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		if _, known := refs[key]; !known && len(refs) < len(records)+1024 {
			var ref natRevision
			if o.revisions.Lookup(&key, &ref) == nil && ref.Writers == 0 && ref.Members == 0 {
				refs[key] = ref
			}
		}
		if index.NatNS != 0 {
			wanted[index.NatNS] = true
		}
	}
	files, err := namespaceFiles(ctx)
	if err != nil {
		o.report(1, "NAT calibration namespace discovery incomplete")
		return nil, 0, 0
	}
	defer closeNamespaces(files)
	sort.Slice(files, func(i, j int) bool { return files[i].id < files[j].id })
	eligible := []namespaceFile{}
	for _, ns := range files {
		if wanted[ns.id] {
			eligible = append(eligible, ns)
		}
	}
	if len(eligible) == 0 {
		return nil, 0, 0
	}
	ns := eligible[o.calibrationCursor%len(eligible)]
	o.calibrationCursor++
	live, started, err := dumpConntrack(ctx, ns)
	if err != nil {
		o.report(1, "NAT calibration unavailable or incomplete; affected tuples remain unknown")
		log.Debugf("NAT calibration: %v", err)
		return nil, 0, 0
	}
	return live, ns.id, started
}
