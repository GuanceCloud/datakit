// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/sensitive"
)

func selectedLogPath(query url.Values, dk *ws.DataKit) (string, error) {
	switch query.Get("type") {
	case "", "log":
		return dk.DataKitRuntimeInfo.Log, nil
	case "gin.log":
		return dk.DataKitRuntimeInfo.GinLog, nil
	default:
		return "", fmt.Errorf("unsupported log source")
	}
}
func pageLogFile(query url.Values, dk *ws.DataKit) (*logPage, error) {
	path, err := selectedLogPath(query, dk)
	if err != nil {
		return nil, err
	}
	if path == "stdout" {
		return nil, fmt.Errorf("stdout is not supported")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := file.Close(); err != nil {
			l.Warnf("close log page file: %s", err)
		}
	}()
	limit := ws.MaxLogPageLines
	if value := query.Get("limit"); value != "" {
		limit, err = strconv.Atoi(value)
		if err != nil {
			return nil, fmt.Errorf("invalid log page limit")
		}
	}
	var before *int64
	if value := query.Get("before"); value != "" {
		offset, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, errLogFileChanged
		}
		before = &offset
	}
	page, err := readLogPage(file, limit, before, query.Get("file"))
	if err != nil {
		return nil, err
	}
	page.Text = sensitive.RedactLogString(page.Text)
	return page, nil
}
func getDatakitLogPageAction(_ *ws.Client, response *ws.DCAResponse, data *ws.ActionData, dk *ws.DataKit) {
	page, err := pageLogFile(data.Query, dk)
	if err != nil {
		code, name := 400, "log.page.failed"
		if errors.Is(err, errLogFileChanged) {
			code, name = 409, "log.cursor.stale"
		}
		response.SetError(&ws.ResponseError{Code: code, ErrorCode: name, ErrorMsg: err.Error()})
		return
	}
	response.SetSuccess(page)
}
