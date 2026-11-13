// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
)

// Bound discovery before expanding user-supplied networks.
const maxTargets = 65536

func getIPsInRange(ctx context.Context, ips []string, protocol string, targetPorts []int, workers int) []string {
	reachable := make([]bool, len(ips))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(workers, len(ips)) {
		wg.Go(func() {
			for i := range jobs {
				for _, port := range targetPorts {
					if isPortOpen(ctx, protocol, ips[i], port, 3*time.Second) {
						reachable[i] = true
						break
					}
					if ctx.Err() != nil {
						break
					}
				}
			}
		})
	}
scan:
	for i := range ips {
		select {
		case <-ctx.Done():
			break scan
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	var result []string
	for i, ok := range reachable {
		if ok {
			result = append(result, ips[i])
		}
	}
	reachableIPCountVec.WithLabelValues().Set(float64(len(result)))
	return result
}

func getIPsFromCIDRs(cidrs []string) ([]string, error) {
	var ips []string
	for _, cidr := range cidrs {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR %s: %w", cidr, err)
		}
		if ip.To4() == nil {
			return nil, fmt.Errorf("only IPv4 CIDRs are supported: %s", cidr)
		}
		ones, _ := network.Mask.Size()
		count := uint64(1) << (32 - ones)
		first := uint64(binary.BigEndian.Uint32(network.IP.To4()))
		// /31 and /32 have no network/broadcast addresses to exclude.
		if ones < 31 {
			first++
			count -= 2
		}
		if count > maxTargets-uint64(len(ips)) {
			return nil, fmt.Errorf("CIDRs exceed the limit of %d addresses", maxTargets)
		}
		for offset := uint64(0); offset < count; offset++ {
			addr := make(net.IP, net.IPv4len)
			binary.BigEndian.PutUint32(addr, uint32(first+offset))
			ips = append(ips, addr.String())
		}
	}
	return ips, nil
}

func isPortOpen(ctx context.Context, protocol, ip string, port int, timeout time.Duration) bool {
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, protocol, net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func unique(slice []string) []string {
	result := make([]string, 0, len(slice))
	seen := make(map[string]struct{}, len(slice))
	for _, item := range slice {
		if _, ok := seen[item]; !ok {
			seen[item] = struct{}{}
			result = append(result, item)
		}
	}
	return result
}
