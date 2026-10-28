// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

// ForwardOpenLineage sends one raw event through the first configured DataWay
// endpoint. The caller owns the response body and must close it.
func (dw *Dataway) ForwardOpenLineage(ctx context.Context, body []byte, contentType, contentEncoding string) (*http.Response, error) {
	if dw == nil {
		return nil, errors.New("no DataWay configured")
	}

	for _, ep := range dw.eps {
		target, ok := ep.CategoryURL[datakit.OpenLineage]
		if !ok || target == "" {
			continue
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("unable to prepare OpenLineage request")
		}
		req.Header.Set("Content-Type", contentType)
		if contentEncoding != "" {
			req.Header.Set("Content-Encoding", contentEncoding)
		}
		for _, name := range []string{"User-Agent", "Referer"} {
			if value := ep.HTTPHeaders[name]; value != "" {
				req.Header.Set(name, value)
			}
		}
		if dw.EnableSinker {
			if value := dw.GlobalTagsHTTPHeaderValue(); value != "" {
				req.Header.Set(dw.SinkHeaderKey(), value)
			}
		}

		return ep.SendReqNoRedirect(req)
	}

	return nil, errors.New("no OpenLineage DataWay endpoint configured")
}
