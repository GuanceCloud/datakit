//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/dnsflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/offset"
)

// Real DNS capture, kernel socket tracing and the DataKit write receiver run
// together only in an explicitly enabled, isolated privileged VM. Its init
// assigns 10.23.71.1, .2 and .53; loopback addresses are intentionally filtered
// by the production netflow collector.
func TestNativeDNSBindingLongLivedConnection(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_DNS_BINDING_TESTS") != "1" {
		t.Skip("requires an isolated privileged VM")
	}
	const domain = "tidb.validation.example"
	const ttl = 4
	address := net.IPv4(10, 23, 71, 2)
	type observation struct {
		domain        string
		written, read int64
	}
	received := make(chan observation, 128)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wr := httpapi.GetAPIWriteResult()
		defer httpapi.PutAPIWriteResult(wr)
		if err := wr.APIV1Write(r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, pt := range wr.Points {
			if pt.Name() != "netflow" || pt.Get("server_ip") != address.String() || pt.Get("conn_side") != "client" {
				continue
			}
			name, _ := pt.Get("server_domain").(string)
			written, _ := pt.Get("bytes_written").(int64)
			read, _ := pt.Get("bytes_read").(int64)
			select {
			case received <- observation{name, written, read}:
			default:
				t.Error("test receiver overflow")
			}
		}
	}))
	defer receiver.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exporter.Init(ctx, exporter.WithAPIServer(receiver.URL))
	t.Setenv("DK_EBPF_NETFLOW_MAP_MAX_ENTRIES", "1024")
	netflow.SetEnableUDP(false)
	plan, err := offset.ResolveKernelOffsets(nil, false, true)
	require.NoError(t, err)
	tracer := netflow.NewNetFlowTracer(nil)
	rt, err := tracer.StartRuntime(plan.Patches, nil, true)
	require.NoError(t, err)
	defer rt.Close() //nolint:errcheck
	require.NoError(t, tracer.Run(ctx, rt, nil, 500*time.Millisecond))
	defer tracer.Close()

	record := dnsflow.NewDNSRecord()
	netflow.SetDNSRecord(record)
	defer netflow.SetDNSRecord(nil)
	capture, err := dnsflow.NewTPacketDNS()
	require.NoError(t, err)
	captureCtx, stopCapture := context.WithCancel(context.Background())
	captured := make(chan struct{})
	go func() {
		defer close(captured)
		dnsflow.NewDNSFlowTracer().Run(captureCtx, capture, nil, record, time.Hour)
	}()
	defer func() { stopCapture(); <-captured }()

	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(10, 23, 71, 53), Port: 53})
	require.NoError(t, err)
	defer server.Close() //nolint:errcheck
	client, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(10, 23, 71, 1)}, server.LocalAddr().(*net.UDPAddr))
	require.NoError(t, err)
	defer client.Close() //nolint:errcheck
	require.NoError(t, server.SetDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, client.SetDeadline(time.Now().Add(5*time.Second)))
	question := layers.DNSQuestion{Name: []byte(domain), Type: layers.DNSTypeA, Class: layers.DNSClassIN}
	query := &layers.DNS{ID: 7149, RD: true, Questions: []layers.DNSQuestion{question}}
	buf := gopacket.NewSerializeBuffer()
	require.NoError(t, query.SerializeTo(buf, gopacket.SerializeOptions{FixLengths: true}))
	_, err = client.Write(buf.Bytes())
	require.NoError(t, err)
	wire := make([]byte, 4096)
	_, peer, err := server.ReadFromUDP(wire)
	require.NoError(t, err)
	answer := &layers.DNS{ID: query.ID, QR: true, RD: true, RA: true, Questions: []layers.DNSQuestion{question},
		Answers: []layers.DNSResourceRecord{{Name: []byte(domain), Type: layers.DNSTypeA, Class: layers.DNSClassIN, TTL: ttl, IP: address}}}
	buf = gopacket.NewSerializeBuffer()
	require.NoError(t, answer.SerializeTo(buf, gopacket.SerializeOptions{FixLengths: true}))
	_, err = server.WriteToUDP(buf.Bytes(), peer)
	require.NoError(t, err)
	_, err = client.Read(wire)
	require.NoError(t, err)
	var ns syscall.Stat_t
	require.NoError(t, syscall.Stat("/proc/self/ns/net", &ns))
	namespace := strconv.FormatUint(ns.Ino, 10)
	require.Eventually(t, func() bool { return record.LookupForConnection(address.String(), "10.23.71.1", namespace) == domain }, time.Second, 10*time.Millisecond, "real DNS capture missed the scoped answer")

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: address, Port: 4000})
	require.NoError(t, err)
	defer listener.Close() //nolint:errcheck
	a, err := net.DialTCP("tcp4", &net.TCPAddr{IP: net.IPv4(10, 23, 71, 1)}, listener.Addr().(*net.TCPAddr))
	require.NoError(t, err)
	defer a.Close() //nolint:errcheck
	b, err := listener.AcceptTCP()
	require.NoError(t, err)
	defer b.Close() //nolint:errcheck
	exchange := func() {
		require.NoError(t, a.SetDeadline(time.Now().Add(time.Second)))
		require.NoError(t, b.SetDeadline(time.Now().Add(time.Second)))
		_, err := a.Write([]byte("request"))
		require.NoError(t, err)
		_, err = io.ReadFull(b, make([]byte, 7))
		require.NoError(t, err)
		_, err = b.Write([]byte("response"))
		require.NoError(t, err)
		_, err = io.ReadFull(a, make([]byte, 8))
		require.NoError(t, err)
	}
	waitReport := func() (int64, int64) {
		var written, read int64
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for written < 7 || read < 8 {
			select {
			case row := <-received:
				require.Equal(t, domain, row.domain, "the observed socket lost its DNS binding")
				written += row.written
				read += row.read
			case <-deadline.C:
				t.Fatalf("missing netflow report: written=%d read=%d", written, read)
			}
		}
		require.Equal(t, int64(7), written)
		require.Equal(t, int64(8), read)
		return written, read
	}
	exchange()
	waitReport()
	time.Sleep((ttl + 1) * time.Second)
	require.Empty(t, record.LookupForConnection(address.String(), "10.23.71.1", namespace), "DNS expiry control failed")
	exchange()
	written, read := waitReport()
	t.Logf("native_dns_long_connection domain=%s ttl=%ds retained_after_expiry=true datakit_receiver=true bytes_written=%d bytes_read=%d", domain, ttl, written, read)
}
