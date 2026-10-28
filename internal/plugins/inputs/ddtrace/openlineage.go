// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
)

const (
	openLineageRoute        = "/openlineage/api/v1/lineage"
	defaultLineageBodyMB    = int64(64)
	maxLineageResponseBytes = 64 << 10
)

func (ipt *Input) handleOpenLineage(w http.ResponseWriter, r *http.Request) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	rawEncoding := r.Header.Get("Content-Encoding")
	encoding := strings.TrimSpace(rawEncoding)
	if encoding != "" && !strings.EqualFold(encoding, "gzip") {
		http.Error(w, "Content-Encoding must be gzip or empty", http.StatusUnsupportedMediaType)
		return
	}

	limitMB := ipt.MaxLineageBodyMB
	if limitMB <= 0 || limitMB > (1<<62)/(1<<20) {
		limitMB = defaultLineageBodyMB
	}
	if r.ContentLength > limitMB<<20 {
		http.Error(w, "OpenLineage body too large", http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limitMB<<20))
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			http.Error(w, "OpenLineage body too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "unable to read OpenLineage body", http.StatusBadRequest)
		}
		return
	}
	if len(body) == 0 {
		http.Error(w, "OpenLineage body is empty", http.StatusBadRequest)
		return
	}

	if config.Cfg == nil || config.Cfg.Dataway == nil {
		openLineageUnavailable(w)
		return
	}
	resp, err := config.Cfg.Dataway.ForwardOpenLineage(r.Context(), body, r.Header.Get("Content-Type"), rawEncoding)
	if err != nil {
		openLineageUnavailable(w)
		return
	}
	defer resp.Body.Close()

	// A redirect could carry a token-bearing URL. Do not expose its Location.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		openLineageUnavailable(w)
		return
	}
	if value := resp.Header.Get("Retry-After"); value != "" {
		w.Header().Set("Retry-After", value)
	} else if resp.StatusCode == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	if resp.StatusCode >= 400 {
		// Downstream error bodies can contain an endpoint URL or credential.
		http.Error(w, "OpenLineage DataWay rejected request", resp.StatusCode)
		return
	}
	if value := resp.Header.Get("Content-Type"); value != "" {
		w.Header().Set("Content-Type", value)
	}
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxLineageResponseBytes))
	if err != nil {
		openLineageUnavailable(w)
		return
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := w.Write(responseBody); err != nil {
		log.Debugf("OpenLineage response write failed: %s", err)
	}
}

func openLineageUnavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	http.Error(w, "OpenLineage DataWay unavailable", http.StatusServiceUnavailable)
}
