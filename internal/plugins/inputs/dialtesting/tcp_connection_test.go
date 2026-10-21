// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTCPConnectionScheduledAndOneShot(t *testing.T) {
	oldWorker := dialWorker
	dialWorker = &worker{sender: &mockSender{}, jobChans: make(chan *jobData, 1)}
	t.Cleanup(func() { dialWorker = oldWorker })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, listener.Close()) })
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddress := closed.Addr().String()
	require.NoError(t, closed.Close())
	ipt := defaultInput()
	ipt.DisableInternalNetworkTask = false
	t.Cleanup(ipt.Terminate)
	for actual, address := range map[string]string{
		"established": listener.Addr().String(),
		"refused":     closedAddress,
		"timeout":     os.Getenv("TCP_CONNECTION_DROP_ADDRESS"),
	} {
		t.Run(actual, func(t *testing.T) {
			if address == "" {
				t.Skip("set TCP_CONNECTION_DROP_ADDRESS to verify scheduled and one-shot runs with real packet loss")
			}
			host, port, err := net.SplitHostPort(address)
			require.NoError(t, err)
			for _, trigger := range []string{triggerTypeScheduled, triggerTypeManual} {
				t.Run(trigger, func(t *testing.T) {
					for _, expected := range []string{"established", "refused", "timeout"} {
						t.Run(expected, func(t *testing.T) {
							taskJSON := fmt.Sprintf(`{
				"external_id":"tcp-connection", "host":%q, "port":%q, "timeout":"100ms",
				"frequency":"1m", "post_url":"http://example.com?token=test",
				"success_when":[{"connection":[{"op":"eq","target":%q}]}]
			}`, host, port, expected)
							task, err := ipt.newTaskFromClassJSON(dt.ClassTCP, taskJSON)
							require.NoError(t, err)
							if trigger == triggerTypeManual {
								require.NoError(t, ipt.runOneShotTask("tcp-test-batch", task))
							} else {
								require.NoError(t, task.Check())
								require.NoError(t, task.RenderTemplateAndInit(nil))
								d := newDialer(task, ipt)
								d.dialingTime = time.Now()
								require.NoError(t, d.runTask())
								require.NoError(t, d.feedIO())
							}
							select {
							case job := <-dialWorker.jobChans:
								assert.Equal(t, expected == actual, job.pt.GetTag("status") == "OK")
								assert.Equal(t, trigger, job.pt.GetTag("trigger_type"))
								assert.Equal(t, expected == actual, job.pt.Get("success") == int64(1))
								assert.Equal(t, actual, job.pt.Get("connection_status"))
							case <-time.After(time.Second):
								t.Fatal("missing TCP result")
							}
						})
					}
				})
			}
		})
	}
}
