// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
)

func TestNetworkEventMessageSurvivesDataKitWriteReceiver(t *testing.T) {
	m := New(DefaultConfig(), nil)
	now := time.Now()
	m.Observe(connectionIssue(now, "receiver-generation", "started", 5))
	m.Observe(connectionIssue(now.Add(time.Second), "receiver-generation", "closed", 7))
	m.flush(now.Add(time.Second), false)
	count := 0
	for _, b := range m.queue {
		if b.Category != point.Logging {
			continue
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/write/logging?input="+InputName, bytes.NewReader(b.Payload))
		req.Header.Set("Content-Type", point.Protobuf.HTTPContentType())
		wr := httpapi.GetAPIWriteResult()
		require.NoError(t, wr.APIV1Write(req))
		require.Equal(t, point.Logging, wr.Category)
		require.Len(t, wr.Points, 1)
		message, ok := wr.Points[0].Get("message").(string)
		require.True(t, ok)
		var doc eventDocument
		require.NoError(t, json.Unmarshal([]byte(message), &doc))
		require.Equal(t, "ebpf_network_event/v1", doc.Schema)
		require.Equal(t, "receiver-generation", doc.Entity.ConnectionID)
		require.Equal(t, "closed", doc.Status)
		require.Len(t, doc.Samples, 2)
		require.Equal(t, "started", doc.Samples[0].Phase)
		require.Equal(t, "closed", doc.Samples[1].Phase)
		httpapi.PutAPIWriteResult(wr)
		count++
	}
	require.Equal(t, 1, count)
}
