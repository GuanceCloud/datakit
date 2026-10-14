//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"runtime"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

const listenDiagMaxEntries = 65536

// Namespace restoration happens on a dedicated thread. A failed restore retires
// that thread instead of returning it to Go's scheduler inside a container.
func openListenDiag(ns netns.NsHandle) (int, error) {
	fd := -1
	var result error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		unlock := true
		defer func() {
			if unlock {
				runtime.UnlockOSThread()
			}
		}()
		previous, err := netns.Get()
		if err != nil {
			result = err
			return
		}
		defer previous.Close() //nolint:errcheck
		if !ns.Equal(previous) {
			if err = netns.Set(ns); err != nil {
				result = err
				return
			}
			defer func() {
				if err := netns.Set(previous); err != nil {
					unlock = false
					if fd >= 0 {
						_ = unix.Close(fd)
						fd = -1
					}
					result = fmt.Errorf("restore listen diagnostic namespace: %w", err)
				}
			}()
		}
		fd, result = unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_INET_DIAG)
	}()
	<-done
	return fd, result
}
func (nns *netnsHandle) listenDiag() ([]*tcpPortInf, error) {
	fd, err := openListenDiag(nns.netns)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := unix.Close(fd); err != nil {
			log.Debugf("close listen diagnostic socket: %v", err)
		}
	}()
	timeout := unix.NsecToTimeval(int64(2 * time.Second))
	if err = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout); err != nil {
		return nil, err
	}
	if err = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &timeout); err != nil {
		return nil, err
	}
	if err = unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}
	result := make([]*tcpPortInf, 0)
	for i, family := range []byte{unix.AF_INET, unix.AF_INET6} {
		records, err := readListenDiag(fd, family, uint32(i+1))
		if err != nil {
			return nil, err
		}
		result = append(result, records...)
		if len(result) > listenDiagMaxEntries {
			return nil, errors.New("listener diagnostic budget full")
		}
	}
	return result, nil
}
func listenDiagRequest(family byte, seq uint32) []byte {
	data := make([]byte, 72)
	binary.NativeEndian.PutUint32(data, uint32(len(data)))
	binary.NativeEndian.PutUint16(data[4:], unix.SOCK_DIAG_BY_FAMILY)
	binary.NativeEndian.PutUint16(data[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	binary.NativeEndian.PutUint32(data[8:], seq)
	data[16], data[17], data[18] = family, unix.IPPROTO_TCP, 1<<(netlink.INET_DIAG_TCLASS-1) // TCLASS also requests SKV6ONLY.
	binary.NativeEndian.PutUint32(data[20:], 1<<10)                                          // TCP_LISTEN only.
	return data
}
func readListenDiag(fd int, family byte, seq uint32) ([]*tcpPortInf, error) {
	if err := unix.Sendto(fd, listenDiagRequest(family, seq), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}
	var buffer [64 << 10]byte
	var result []*tcpPortInf
	deadline := time.Now().Add(2 * time.Second)
	for {
		if time.Now().After(deadline) {
			return nil, errors.New("listener diagnostic deadline exceeded")
		}
		n, from, err := unix.Recvfrom(fd, buffer[:], unix.MSG_TRUNC)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		sender, ok := from.(*unix.SockaddrNetlink)
		if !ok || sender.Pid != 0 {
			return nil, errors.New("invalid listener diagnostic sender")
		}
		if n > len(buffer) {
			return nil, errors.New("truncated listener diagnostic datagram")
		}
		messages, err := syscall.ParseNetlinkMessage(buffer[:n])
		if err != nil {
			return nil, err
		}
		if len(messages) == 0 {
			return nil, errors.New("empty listener diagnostic datagram")
		}
		for _, message := range messages {
			if message.Header.Seq != seq || message.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
				return nil, errors.New("incomplete listener diagnostic dump")
			}
			switch message.Header.Type {
			case unix.NLMSG_DONE:
				if len(message.Data) >= 4 {
					code := int32(binary.NativeEndian.Uint32(message.Data))
					if code != 0 {
						return nil, syscall.Errno(-code)
					}
				}
				return result, nil
			case unix.NLMSG_ERROR:
				if len(message.Data) < 4 {
					return nil, errors.New("short listener diagnostic error")
				}
				code := int32(binary.NativeEndian.Uint32(message.Data))
				if code != 0 {
					return nil, syscall.Errno(-code)
				}
			case unix.SOCK_DIAG_BY_FAMILY:
				listener, err := parseListenDiag(message.Data, family)
				if err != nil {
					return nil, err
				}
				result = append(result, listener)
				if len(result) > listenDiagMaxEntries {
					return nil, errors.New("listener diagnostic budget full")
				}
			default:
				return nil, fmt.Errorf("unknown listener diagnostic message %d", message.Header.Type)
			}
		}
	}
}
func parseListenDiag(data []byte, family byte) (*tcpPortInf, error) {
	if len(data) < 72 || data[0] != family || data[1] != 10 {
		return nil, errors.New("invalid listener diagnostic record")
	}
	ip := net.IP(data[8:24])
	if family == unix.AF_INET {
		ip = net.IP(data[8:12])
	}
	entry := &tcpPortInf{IP: ip.String(), Port: int(binary.BigEndian.Uint16(data[4:])), St: string(TCPListen)}
	attrs, err := nl.ParseRouteAttr(data[72:])
	if err != nil {
		return nil, err
	}
	for _, attr := range attrs {
		if attr.Attr.Type == netlink.INET_DIAG_SKV6ONLY && len(attr.Value) == 1 {
			entry.V6 = attr.Value[0] != 0
		}
	}
	return entry, nil
}
