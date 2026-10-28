//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

func TestHTTPTransferDurationProjection(t *testing.T) {
	for _, direction := range []string{DOutging, DIncoming} {
		for _, partial := range []string{"complete", "request_only", "response_only"} {
			for _, proto := range []string{"http1", "http2"} {
				t.Run(proto+"/"+direction+"/"+partial, func(t *testing.T) {
					requestFirst, requestLast, responseFirst, responseLast := int64(10*time.Millisecond), int64(20*time.Millisecond), int64(40*time.Millisecond), int64(80*time.Millisecond)
					wantSent, wantDownload, wantWait := float64(10), float64(40), float64(20)
					if partial == "request_only" {
						responseFirst, responseLast, wantDownload, wantWait = 0, 0, 0, 0
					}
					if partial == "response_only" {
						requestFirst, requestLast, wantSent, wantWait = 0, 0, 0, 0
					}
					wantTS := requestFirst
					if wantTS == 0 {
						wantTS = responseFirst
					}
					txFirst, txLast, rxFirst, rxLast := requestFirst, requestLast, responseFirst, responseLast
					if direction == DIncoming {
						txFirst, txLast, rxFirst, rxLast = rxFirst, rxLast, txFirst, txLast
					}
					var kvs point.KVs
					var timestamp int64
					var ok bool
					var err error
					if proto == "http1" {
						kvs, timestamp, ok, err = buildHTTPLog(nil, nil, &HTTPLogElem{Direction: direction, txFirstByteTS: txFirst, txLastByteTS: txLast, rxFirstByteTS: rxFirst, rxLastByteTS: rxLast}, nil, nil, "", nil)
					} else {
						kvs, timestamp, ok, err = buildH2Log(nil, nil, &HTTP2LogElem{Direction: direction, txFirstByteTS: txFirst, txLastByteTS: txLast, rxFirstByteTS: rxFirst, rxLastByteTS: rxLast}, nil, nil, "", nil)
					}
					if err != nil || !ok {
						t.Fatalf("build log: ok=%v err=%v", ok, err)
					}
					if timestamp != wantTS || kvs.Get("cost_req_sent").GetF() != wantSent || kvs.Get("cost_cnt_dl").GetF() != wantDownload || kvs.Get("cost_resp_wait").GetF() != wantWait {
						t.Fatalf("time=%d sent=%v download=%v wait=%v; want %d/%v/%v/%v", timestamp, kvs.Get("cost_req_sent").GetF(), kvs.Get("cost_cnt_dl").GetF(), kvs.Get("cost_resp_wait").GetF(), wantTS, wantSent, wantDownload, wantWait)
					}
				})
			}
		}
	}
}

func TestHTTPDomainProjectionUsesServerEndpoint(t *testing.T) {
	for _, direction := range []string{DOutging, DIncoming} {
		for _, proto := range []string{"http1", "http2"} {
			for _, output := range []string{"metric", "log"} {
				t.Run(proto+"/"+direction+"/"+output, func(t *testing.T) {
					ns := t.Name() + time.Now().Format(time.RFC3339Nano)
					const host = "service.example.test"
					key := PMeta{SrcIP: "10.123.31.1", DstIP: "10.123.31.2", SrcPort: 53123, DstPort: 8080}
					serverIP, clientIP, serverPort, clientPort := key.DstIP, key.SrcIP, key.DstPort, key.SrcPort
					tcpDirection := directionOutgoing
					wantDst := host
					if direction == DIncoming {
						key.SrcPort, key.DstPort = key.DstPort, key.SrcPort
						serverIP, clientIP, serverPort, clientPort = key.SrcIP, key.DstIP, key.SrcPort, key.DstPort
						tcpDirection = directionIncoming
						wantDst = ""
					}
					value := &PValue{sMACEQ: true, tcpInfo: TCPLog{direction: tcpDirection, roleSource: netrole.Observed}}
					elem := &HTTPLogElem{Direction: direction, Method: "GET", Host: host, StatusCode: 200, hState: 2}
					h2 := &HTTP2LogElem{Direction: direction, Method: "GET", Host: host, StatusCode: 200, hState: 2}
					var agg FlowAggHTTP
					if output == "metric" {
						if proto == "http1" {
							observeHTTPMetric(&key, value, elem, &agg, ns, []string{key.SrcIP})
						} else {
							observeH2Metric(&key, value, h2, &agg, ns, []string{key.SrcIP})
						}
						pts := agg.ToPoint(nil, nil)
						if len(pts) != 1 || pts[0].GetTag("server_domain") != host || pts[0].GetTag("dst_domain") != wantDst {
							t.Fatalf("incorrect aggregate domains: %+v", pts)
						}
					} else {
						// Transaction Host wins over an earlier virtual host in a shared base.
						base := point.NewTags(map[string]string{"direction": direction, "server_domain": "previous.example.test", "dst_domain": "previous.example.test"})
						if direction == DIncoming {
							base = base.SetTag("dst_domain", "client.example.test")
							wantDst = "client.example.test"
						}
						var kvs point.KVs
						var ok bool
						var err error
						if proto == "http1" {
							kvs, _, ok, err = buildHTTPLog(&key, value, elem, base, nil, ns, nil)
						} else {
							kvs, _, ok, err = buildH2Log(&key, value, h2, base, nil, ns, nil)
						}
						if err != nil || !ok {
							t.Fatalf("build log: ok=%v err=%v", ok, err)
						}
						if kvs.Get("server_domain").GetS() != host || kvs.Get("dst_domain").GetS() != wantDst {
							t.Fatalf("incorrect log domains: server=%q dst=%q", kvs.Get("server_domain").GetS(), kvs.Get("dst_domain").GetS())
						}
						if base.Get("server_domain").GetS() != "previous.example.test" {
							t.Fatal("transaction mutated the shared base")
						}
					}
					if got := netflow.LookupPeerDomain(serverIP, uint32(serverPort), "tcp", ns); got != host {
						t.Fatalf("server domain=%q want=%q", got, host)
					}
					if got := netflow.LookupPeerDomain(clientIP, uint32(clientPort), "tcp", ns); got != "" {
						t.Fatalf("Host assigned to client endpoint: %q", got)
					}
					netflow.RecordPeerDomain(clientIP, uint32(clientPort), "tcp", ns, "client.example.test")
					common := buildCommKVs(&key, value, &TCPConns{nsUID: ns})
					wantCommonDst := host
					if direction == DIncoming {
						wantCommonDst = "client.example.test"
					}
					if common.Get("server_domain").GetS() != host || common.Get("dst_domain").GetS() != wantCommonDst {
						t.Fatalf("common domains: server=%q dst=%q", common.Get("server_domain").GetS(), common.Get("dst_domain").GetS())
					}
					var tcp FlowAggTCP
					tcp.Append(&key, &TCPMetrics{BytesWritten: 1}, ns, tcpDirection, false, true, []string{key.SrcIP})
					if pts := tcp.ToPoint(nil, nil); len(pts) != 1 || pts[0].GetTag("server_domain") != host {
						t.Fatalf("incorrect TCP aggregate domains: %+v", pts)
					}
				})
			}
		}
	}
}
