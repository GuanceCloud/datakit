// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

func TestDNSTCPMalformedAdditionalRecord(t *testing.T) {
	for _, recordType := range []dnsmessage.Type{0, dnsmessage.TypeSVCB, dnsmessage.TypeHTTPS} {
		name := recordType.String()
		if recordType == 0 {
			name = "valid response"
		}
		t.Run(name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))

			serverErr := make(chan error, 1)
			t.Cleanup(func() {
				require.NoError(t, listener.Close())
				require.NoError(t, <-serverErr)
			})
			serve := func() error {
				conn, err := listener.Accept()
				if err != nil {
					return err
				}
				defer conn.Close()
				if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					return err
				}
				var size [2]byte
				if _, err := io.ReadFull(conn, size[:]); err != nil {
					return err
				}
				request := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, err := io.ReadFull(conn, request); err != nil {
					return err
				}
				var message dnsmessage.Message
				if err := message.Unpack(request); err != nil {
					return err
				}
				message.Response = true
				message.Additionals = nil
				response, err := message.Pack()
				if err != nil {
					return err
				}
				if recordType != 0 {
					binary.BigEndian.PutUint16(response[10:12], 1)
					additional := []byte{0} // Root owner name.
					additional = binary.BigEndian.AppendUint16(additional, uint16(recordType))
					additional = binary.BigEndian.AppendUint16(additional, uint16(dnsmessage.ClassINET))
					additional = binary.BigEndian.AppendUint32(additional, 0)
					// RDLENGTH includes a missing 32-byte parameter value.
					additional = binary.BigEndian.AppendUint16(additional, 39)
					response = append(response, append(additional, 0, 1, 0, 0, 1, 0, 32)...)
				}
				binary.BigEndian.PutUint16(size[:], uint16(len(response)))
				_, err = io.Copy(conn, bytes.NewReader(append(size[:], response...)))
				return err
			}
			go func() { serverErr <- serve() }()

			_, port, err := net.SplitHostPort(listener.Addr().String())
			require.NoError(t, err)
			raw, err := json.Marshal(map[string]any{
				"external_id": "dns-malformed-additional", "status": "OK", "frequency": "1m",
				"domain": "example.com", "dns_server": "127.0.0.1", "port": port,
				"protocol": "tcp", "timeout": "2s", "record_types": []string{"A"},
				"success_when": []any{map[string]any{"response_time": "2s"}},
			})
			require.NoError(t, err)
			task, err := (&Input{}).newTaskFromClassJSON(dt.ClassDNS, string(raw))
			require.NoError(t, err)
			require.NoError(t, task.Check())
			require.NoError(t, task.RenderTemplateAndInit(nil))
			require.NotPanics(t, func() { require.NoError(t, task.Run()) })
			tags, fields := task.GetResults()
			if recordType == 0 {
				require.Equal(t, "OK", tags["status"])
				require.EqualValues(t, 1, fields["success"])
				return
			}
			require.Equal(t, "FAIL", tags["status"])
			require.EqualValues(t, -1, fields["success"])
			require.Equal(t, "invalid_response", fields["error_code"])
			require.Contains(t, fields["dns_queries"], `"error_code":"invalid_response"`)
		})
	}
}

func TestDNSOnlineTaskAndReporting(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer conn.Close()
	go func() {
		buf := make([]byte, 4096)
		n, peer, e := conn.ReadFrom(buf)
		if e != nil {
			return
		}
		var m dnsmessage.Message
		if m.Unpack(buf[:n]) != nil {
			return
		}
		m.Response = true
		m.Additionals = nil
		q := m.Questions[0]
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: dnsmessage.ClassINET, TTL: 300},
			Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 10}},
		}}
		data, _ := m.Pack()
		_, _ = conn.WriteTo(data, peer)
	}()
	_, port, err := net.SplitHostPort(conn.LocalAddr().String())
	require.NoError(t, err)
	raw, err := json.Marshal(map[string]any{
		"external_id": "dns-task", "name": "DNS example", "status": "OK", "frequency": "1m",
		"domain": "example.com", "dns_server": "resolver.example.com", "server_ip": "127.0.0.1",
		"port": port, "protocol": "udp", "timeout": "1s",
		"success_when": []any{map[string]any{"at_least_one_record": map[string]any{"of_type_a": []any{map[string]any{"is": "203.0.113.10"}}}}},
	})
	require.NoError(t, err)
	ipt := &Input{}
	task, err := ipt.newTaskFromClassJSON(dt.ClassDNS, string(raw))
	require.NoError(t, err)
	require.IsType(t, &dt.DNSTask{}, task)
	require.NoError(t, task.Check())
	require.NoError(t, task.RenderTemplateAndInit(nil))
	d := newDialer(task, ipt)
	require.NoError(t, d.checkInternalNetwork())
	require.Equal(t, "dns_dial_testing", d.measurementInfo.Name)
	require.NoError(t, task.Run())
	tags, fields := task.GetResults()
	require.Equal(t, "OK", tags["status"])
	require.Equal(t, "127.0.0.1", tags["dest_ip"])
	require.Equal(t, int64(1), fields["success"])
	require.JSONEq(t, `[{"name":"example.com.","type":"A","class":"IN","ttl":300,"value":"203.0.113.10"}]`, extractDNSRecords(t, fields))
	for k := range fields {
		require.Contains(t, d.measurementInfo.Fields, k)
	}
	require.Equal(t, dt.ClassDNS, oneShotMetricProtocol(dt.ClassDNS))
	require.Equal(t, inputs.TimestampUS, d.measurementInfo.Fields["ssl_cert_not_after"].(*inputs.FieldInfo).Unit)
	d.triggerType, d.runBatchID, d.seqNumber = triggerTypeManual, "dns-manual-batch", 1
	d.enrichPointResult(tags, fields, "dns-node")
	require.Equal(t, "dns-task", fields["task_id"])
	require.EqualValues(t, 1, fields["seq_number"])
	require.Equal(t, triggerTypeManual, tags["trigger_type"])
	require.Equal(t, "dns-manual-batch", tags["run_batch_id"])
	require.Equal(t, "dns-node", tags["node_name"])
}

func TestDNSUpdatedTaskKeepsAddressPolicy(t *testing.T) {
	ipt := defaultInput()
	raw := `{"external_id":"dns-update","status":"OK","frequency":"1m","domain":"example.com",
		"dns_server":"resolver.invalid","server_ip":"127.0.0.1","success_when":[{"response_time":"1s"}]}`
	current, err := ipt.newTaskFromClassJSON(dt.ClassDNS, raw)
	require.NoError(t, err)
	require.NoError(t, current.Check())
	d := newDialer(current, ipt)
	require.NoError(t, d.checkInternalNetwork())
	updated, err := ipt.newTaskFromClassJSON(dt.ClassDNS, raw)
	require.NoError(t, err)
	require.NoError(t, updated.Check())
	require.NoError(t, d.doUpdateTask(updated))
	// Match the scheduler update path before executing the replacement task.
	require.NoError(t, d.checkInternalNetwork())
	require.NoError(t, d.task.Run())
	tags, fields := d.task.GetResults()
	require.Equal(t, "FAIL", tags["status"])
	require.Equal(t, "address_denied", fields["error_code"])
	require.NotContains(t, fields, "response_time")
}

func TestDNSDispatchUpdatesExistingTask(t *testing.T) {
	ipt := defaultInput()
	raw := `{"external_id":"dns-dispatch","status":"OK","frequency":"1m","domain":"example.com",
		"dns_server":"resolver.invalid","server_ip":"127.0.0.1","success_when":[{"response_time":"1s"}]}`
	current, err := ipt.newTaskFromClassJSON(dt.ClassDNS, raw)
	require.NoError(t, err)
	d := newDialer(current, ipt)
	ipt.curTasks.Store(current.ID(), d)
	payload, err := json.Marshal(map[string]any{"content": map[string]any{dt.ClassDNS: []string{raw}}})
	require.NoError(t, err)
	require.NoError(t, ipt.dispatchTasks(payload))
	select {
	case updated := <-d.updateCh:
		require.IsType(t, &dt.DNSTask{}, updated)
		require.NoError(t, updated.CheckTask())
		require.Equal(t, "dns-dispatch", updated.GetExternalID())
	default:
		t.Fatal("DNS task was ignored instead of dispatched")
	}
}

func extractDNSRecords(t *testing.T, fields map[string]interface{}) string {
	t.Helper()
	var rows []map[string]any
	require.NoError(t, json.Unmarshal([]byte(fields["dns_queries"].(string)), &rows))
	require.Len(t, rows, 1)
	data, err := json.Marshal(rows[0]["records"])
	require.NoError(t, err)
	return string(data)
}

func TestDNSPolicyChecksPinnedAddress(t *testing.T) {
	ipt := &Input{DisableInternalNetworkTask: true}
	task, err := ipt.newTaskFromClassJSON(dt.ClassDNS, `{
        "domain":"example.com", "dns_server":"resolver.invalid", "server_ip":"127.0.0.1", "timeout":"50ms",
        "success_when":[{"response_time":"1s"}]
    }`)
	require.NoError(t, err)
	require.NoError(t, task.RenderTemplateAndInit(nil))
	require.NoError(t, newDialer(task, ipt).checkInternalNetwork())
	require.NoError(t, task.Run())
	tags, fields := task.GetResults()
	require.Equal(t, "FAIL", tags["status"])
	require.Equal(t, "address_denied", fields["error_code"])
	require.NotContains(t, tags, "dest_ip")
	require.Contains(t, fields["assertion_results"], `"status":"skipped"`)
	require.Equal(t, "invalid DNS task configuration", safeDNSTaskError(dt.ClassDNS, nil, "secret"))
}
