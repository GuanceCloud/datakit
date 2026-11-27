// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/sensitive"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/version"
)

const (
	errorCodeServerError = "server.error"
)

type getTokenByCodeContent struct {
	Token         string `json:"token"`
	WorkspaceUUID string `json:"workspaceUUID"`
}

func ssoLoginHandler(c *gin.Context) {
	code := c.Query("code")
	if code == "" {
		c.String(400, "code is empty")
		return
	}

	api := consoleAPIInfo[getTokenByCodePath]
	apiURL, err := url.Parse(getConsoleAPIURL(api[1]))
	if err != nil {
		l.Errorf("failed to parse url: %s", err.Error())
		c.String(500, "failed to validate")
		return
	}
	query := url.Values{
		"auth_code": []string{code},
	}
	apiURL.RawQuery = query.Encode()

	resp, err := consoleClient.Get(apiURL.String())
	if err != nil {
		l.Errorf("failed to get token from console: %s", err.Error())
		c.String(500, "failed to get token from console")
		return
	}
	defer resp.Body.Close() // nolint:errcheck

	content := &getTokenByCodeContent{}
	bodyRes := ws.DCAResponse{
		Content: content,
	}

	if err := json.NewDecoder(resp.Body).Decode(&bodyRes); err != nil {
		l.Errorf("failed to decode response from console: %s", err.Error())
		c.String(500, "failed to decode response from console")
		return
	}

	if !bodyRes.Success {
		c.String(500, "failed to get token from console, err code is: %s", bodyRes.ErrorCode)
		return
	}

	setSessionCookies(c, content.Token, content.WorkspaceUUID)

	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Redirect(http.StatusTemporaryRedirect, "/dashboard")
}

func consoleHandler(name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := newHandler(c)

		if api, ok := consoleAPIInfo[name]; !ok {
			h.fatal(500, fmt.Sprintf("unknown api: %s", name))
			return
		} else {
			res, err := h.pipe(api[0], api[1], h.c.Request.Body)
			if err != nil {
				h.fatal(500, err.Error())
				return
			}
			defer res.Body.Close() //nolint:errcheck

			if name == accountPermissionsPath {
				body, err := io.ReadAll(res.Body)
				if err != nil {
					h.fatal(500, "failed to read account permissions")
					return
				}
				var response Response
				if res.StatusCode == http.StatusOK && json.Unmarshal(body, &response) == nil && response.Success &&
					(response.Code == 0 || response.Code == http.StatusOK) {
					setSessionCookies(c, h.getCookie(cookieFrontToken), h.getCookie(cookieWorkspaceUUID))
				}
				c.Data(http.StatusOK, "application/json", body)
				return
			}

			reader := res.Body
			contentLength := res.ContentLength

			h.c.DataFromReader(http.StatusOK, contentLength, "application/json", reader, nil)
		}
	}
}

func logoutHandler(c *gin.Context) {
	h := newHandler(c)
	// clear cookie
	h.c.SetCookie(cookieFrontToken, "", -1, "/", "", false, true)
	h.c.SetCookie(cookieWorkspaceUUID, "", -1, "/", "", false, true)

	h.success()
}

func consoleChangeWorkspaceHandler(c *gin.Context) {
	h := newHandler(c)
	api := consoleAPIInfo[changeWorkspacePath]

	req, err := http.NewRequest(http.MethodPost, getConsoleAPIURL(api[1]), c.Request.Body)
	if err != nil {
		h.fatal(500, err.Error())
		return
	}

	workspaceUUID := c.GetHeader("X-Workspace-Uuid")
	req.Header.Set("X-Workspace-Uuid", workspaceUUID)

	respbody, err := h.doRequest(req)
	if err != nil {
		h.fatal(500, err.Error())
		return
	}

	resp := Response{}
	if err := json.Unmarshal(respbody, &resp); err != nil {
		h.fatal(500, err.Error())
		return
	}

	if !resp.Success {
		h.fatal(500, resp.Message)
		return
	}

	setSessionCookies(c, h.getCookie(cookieFrontToken), workspaceUUID)

	h.success()
}

func consoleRedirectHandler(c *gin.Context) {
	destination := fmt.Sprintf("%s/integration/dca", consoleWebURL)
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusTemporaryRedirect, destination)
}

func datakitLogDownladHandler(ctx *gin.Context) {
	l.Debug("datakit log download handler")
	h := newHandler(ctx)
	datakit := h.getDatakit()
	if datakit == nil {
		h.fatal(400, "datakit not found")
		return
	}

	logType := "log"
	if h.c.Query("type") == "gin.log" {
		logType = "gin.log"
	}

	conn, err := getNewWebsocketConn(ctx.Request.Context(), datakit, ws.GetDatakitLogDownloadAction, nil)
	if err != nil {
		h.fatal(500, fmt.Sprintf("get new websocket connection error: %s", err.Error()))
		return
	}

	defer conn.Close() //nolint:errcheck

	msg := ws.WebsocketMessage{
		Action: ws.GetDatakitLogDownloadAction,
		Data:   ActionData{Query: ctx.Request.URL.Query()},
	}

	if err := conn.WriteMessage(websocket.TextMessage, msg.Bytes()); err != nil {
		h.fatal(500, fmt.Sprintf("write message to websocket error: %s", err.Error()))
		l.Warnf("failed to write message to websocket: %s", err.Error())
		return
	}

	redactor := &logDownloadRedactor{}
	wroteBody := false
	for {
		if messageType, data, err := conn.ReadMessage(); err != nil {
			if wroteBody {
				if flushed := redactor.Flush(); len(flushed) > 0 {
					if _, err := h.c.Writer.Write(flushed); err != nil {
						l.Warnf("write response failed: %s", err.Error())
					}
				}
				return
			}
			h.fatal(500, fmt.Sprintf("read message from websocket error: %s", err.Error()))
			l.Warnf("failed to read message from websocket: %s", err.Error())
			return
		} else {
			l.Info("received messages, length: %d, messageType: %s", len(data), messageType)
			switch messageType {
			case websocket.TextMessage:
				dest := ws.WebsocketMessage{Data: &ws.DCAResponse{}}
				if err := json.Unmarshal(data, &dest); err != nil {
					l.Errorf("failed to unmarshal message: %s", err.Error())
					h.fatal(500, fmt.Sprintf("failed to unmarshal message: %s", err.Error()))
					return
				} else if msg.Action != dest.Action {
					l.Errorf("message action not match: %s, %s", msg.Action, dest.Action)
					h.fatal(500, "message action not match")
					return
				}

				if res, ok := dest.Data.(*ws.DCAResponse); ok {
					if !res.Success {
						h.send(res)
						return
					}
				}
				if wroteBody {
					if flushed := redactor.Flush(); len(flushed) > 0 {
						if _, err := h.c.Writer.Write(flushed); err != nil {
							l.Warnf("write response failed: %s", err.Error())
						}
					}
				}
				return
			case websocket.BinaryMessage:
				h.c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", logType))
				h.c.Header("Content-Type", "application/octet-stream")
				// h.c.Data(200, "application/octet-stream", bytes)
				wroteBody = true
				if redacted := redactor.RedactChunk(data); len(redacted) > 0 {
					if _, err := h.c.Writer.Write(redacted); err != nil {
						l.Warnf("write response failed: %s", err.Error())
						return
					}
				}
			default:
				l.Warnf("got unknow message type: %d", messageType)
				h.fatal(500, fmt.Sprintf("unknown message type: %d", &messageType))
				return
			}
		}
	}
}

const (
	logRedactMaxLineBuffer = 1 << 20 // 1 MiB
	logRedactOversizedLine = "[redacted oversized log line]\n"
)

type logDownloadRedactor struct {
	buf                     []byte
	discardingOversizedLine bool
}

func (r *logDownloadRedactor) RedactChunk(chunk []byte) []byte {
	if len(chunk) == 0 {
		return nil
	}

	r.buf = append(r.buf, chunk...)

	if r.discardingOversizedLine {
		if idx := bytes.IndexByte(r.buf, '\n'); idx >= 0 {
			r.buf = append(r.buf[:0], r.buf[idx+1:]...)
			r.discardingOversizedLine = false
		} else {
			r.buf = r.buf[:0]
			return nil
		}
	}

	if idx := bytes.LastIndexByte(r.buf, '\n'); idx >= 0 {
		out := cloneBytes(r.buf[:idx+1])
		r.buf = append(r.buf[:0], r.buf[idx+1:]...)
		return []byte(sensitive.RedactLogString(string(out)))
	}

	if len(r.buf) <= logRedactMaxLineBuffer {
		return nil
	}

	r.buf = r.buf[:0]
	r.discardingOversizedLine = true
	return []byte(logRedactOversizedLine)
}

func cloneBytes(data []byte) []byte {
	out := make([]byte, len(data))
	copy(out, data)
	return out
}

func (r *logDownloadRedactor) Flush() []byte {
	if r.discardingOversizedLine {
		r.buf = nil
		r.discardingOversizedLine = false
		return nil
	}
	if len(r.buf) == 0 {
		return nil
	}

	out := []byte(sensitive.RedactLogString(string(r.buf)))
	r.buf = nil
	return out
}

func getNewWebsocketConn(ctx context.Context, datakit *ws.DataKit, action string, front *websocket.Conn) (*agentLogConnection, error) {
	client, ok := Manager.getWorkspaceClient(datakit)
	if !ok {
		return nil, ErrDatakitOffline
	}
	connID := rand.Text()
	msg := ws.WebsocketMessage{
		Action: ws.NewWebsocketConnectionAction,
		Data: ActionData{Query: url.Values{
			ws.HeaderNewWebSocketConnectionID: {connID},
			ws.HeaderWebsocketAction:          {action},
		}},
	}
	ch := Manager.initWebsocketConnChan(connID, client)
	defer Manager.deleteWebsocketConnChan(connID)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	select {
	case client.Send <- msg.Bytes():
	case <-client.Close:
		return nil, ErrDatakitOffline
	case <-ctx.Done():
		return nil, ErrRequestTimeout
	}
	select {
	case <-client.Close:
		return nil, ErrDatakitOffline
	case <-ctx.Done():
		return nil, ErrRequestTimeout
	case newConn := <-ch:
		current, ok := Manager.getWorkspaceClient(datakit)
		if !ok || current != client {
			newConn.Close() //nolint:errcheck
			return nil, ErrDatakitOffline
		}
		return client.takeLogConnection(newConn, front)
	}
}

func getLastDatakitVersionHandler(c *gin.Context) {
	h := newHandler(c)
	v, err := fetchDatakitVersion("/datakit/version")
	if err != nil {
		h.fatal(500, err.Error())
		return
	}
	h.success(v)
}

type datakitVersions struct {
	V1 *version.VerInfo `json:"v1,omitempty"`
	V2 *version.VerInfo `json:"v2,omitempty"`
}

type datakitVersionResult struct {
	line    string
	version *version.VerInfo
	err     error
}

func getLastDatakitVersionsHandler(c *gin.Context) {
	h := newHandler(c)
	results := make(chan datakitVersionResult, 2)

	for line, path := range map[string]string{
		"v1": "/datakit/version",
		"v2": "/datakit-v2/version",
	} {
		go func(line, path string) {
			v, err := fetchDatakitVersion(path)
			results <- datakitVersionResult{line: line, version: v, err: err}
		}(line, path)
	}

	versions := datakitVersions{}
	errs := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		result := <-results
		if result.err != nil {
			l.Warnf("failed to get latest Datakit %s version: %s", result.line, result.err.Error())
			errs = append(errs, fmt.Sprintf("%s: %s", result.line, result.err.Error()))
			continue
		}

		switch result.line {
		case "v1":
			if result.version.GetMajor() != 1 {
				errs = append(errs, fmt.Sprintf("v1: unexpected version %q", result.version.VersionString))
				continue
			}
			versions.V1 = result.version
		case "v2":
			if result.version.GetMajor() != 2 {
				errs = append(errs, fmt.Sprintf("v2: unexpected version %q", result.version.VersionString))
				continue
			}
			versions.V2 = result.version
		}
	}

	if versions.V1 == nil && versions.V2 == nil {
		h.fatal(500, fmt.Sprintf("failed to get Datakit versions: %s", strings.Join(errs, "; ")))
		return
	}

	h.success(versions)
}

func fetchDatakitVersion(path string) (*version.VerInfo, error) {
	return fetchVersionURL(strings.TrimRight(staticBaseURL, "/") + path)
}

func fetchVersionURL(versionURL string) (*version.VerInfo, error) {
	req, err := http.NewRequest(http.MethodGet, versionURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request for %s: %w", versionURL, err)
	}

	client := &http.Client{Timeout: 30 * time.Second}

	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", versionURL, err)
	}
	defer res.Body.Close() //nolint:errcheck

	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("get %s: unexpected status %s", versionURL, res.Status)
	}

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body from %s: %w", versionURL, err)
	}

	var v version.VerInfo
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("unmarshal version info from %s: %w", versionURL, err)
	}
	if err := v.Parse(); err != nil {
		return nil, fmt.Errorf("parse version info from %s: %w", versionURL, err)
	}

	return &v, nil
}

func websocketLogHandler(ctx *gin.Context) {
	conn, err := upgrader.Upgrade(ctx.Writer, ctx.Request, nil)
	if err != nil {
		l.Errorf("failed to upgrade websocket connection: %s", err.Error())
		ctx.String(http.StatusInternalServerError, "Failed to upgrade websocket connection")
		return
	}
	defer conn.Close() //nolint:errcheck
	closeCh := make(chan struct{})

	g.Go(func(ctx context.Context) error {
		time.Sleep(time.Second * 5)
		if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
			l.Warnf("failed to send ping message: %s", err.Error())
			close(closeCh)
		}
		return nil
	})

	logType := ctx.Query("type")
	l.Debugf(logType)

	h := newHandler(ctx)
	datakit := h.getDatakit()
	if datakit == nil {
		if ctx.Query("format") == "lines-v1" || ctx.Query("format") == "lines-v2" {
			if err := conn.WriteJSON(logStreamFrame{Protocol: "dca-log-v1", Kind: "error", Code: "datakit.offline"}); err != nil {
				l.Warnf("write log status failed: %s", err)
			}
		} else {
			h.fatal(400, "datakit not found")
		}
		return
	}

	newConn, err := getNewWebsocketConn(ctx.Request.Context(), datakit, ws.GetDatakitLogTailAction, conn)
	if err != nil {
		if ctx.Query("format") == "lines-v1" || ctx.Query("format") == "lines-v2" {
			if writeErr := conn.WriteJSON(logStreamFrame{Protocol: "dca-log-v1", Kind: "error", Code: "datakit.offline"}); writeErr != nil {
				l.Warnf("write log status failed: %s", writeErr)
			}
		} else {
			h.fatal(500, err.Error())
		}
		return
	}
	defer newConn.Close() //nolint:errcheck

	msg := ws.WebsocketMessage{
		Action: ws.GetDatakitLogTailAction,
		Data:   ActionData{Query: ctx.Request.URL.Query()},
	}

	if err := newConn.WriteMessage(websocket.TextMessage, msg.Bytes()); err != nil {
		l.Warnf("failed to write message: %s, exit", err.Error())
		h.fatal(500, fmt.Sprintf("failed to write message: %s", err.Error()))
		return
	}

	var actionError error

	defer func() {
		if actionError != nil {
			if ctx.Query("format") == "lines-v1" || ctx.Query("format") == "lines-v2" {
				code := "log.unavailable"
				var streamErr *logStreamError
				if errors.As(actionError, &streamErr) && streamErr.code != "" {
					code = streamErr.code
				}
				if err := conn.WriteJSON(logStreamFrame{Protocol: "dca-log-v1", Kind: "error", Code: code}); err != nil {
					l.Warnf("write log status failed: %s", err)
				}
				return
			}
			if err := conn.WriteMessage(websocket.TextMessage, []byte(actionError.Error())); err != nil {
				l.Warnf("failed to write message: %s, exit", err.Error())
				return
			}
		}
	}()

	if err := forwardDatakitLogMessages(conn, newConn.Conn, ws.GetDatakitLogTailAction, closeCh, (ctx.Query("format") == "lines-v1" || ctx.Query("format") == "lines-v2")); err != nil && !newConn.parent.exited.Load() {
		actionError = err
	}
}

func forwardDatakitLogMessages(frontConn, datakitConn *websocket.Conn, action string, done <-chan struct{}, framed ...bool) error {
	stop := make(chan struct{})
	doneClosed := make(chan struct{})
	if done != nil {
		go func() {
			select {
			case <-done:
				close(doneClosed)
				_ = datakitConn.Close()
			case <-stop:
			}
		}()
	}
	defer close(stop)

	lineFramer := &logLineFramer{}
	useFrames := len(framed) > 0 && framed[0]
	readLimit := int64(maxLogMessageBytes)
	if useFrames {
		readLimit = maxLogSnapshotMessageBytes
	}
	for {
		raw := json.RawMessage{}
		resp := ws.DCAResponse{
			Content: &raw,
		}
		dest := ws.WebsocketMessage{
			Action: action,
			Data:   &resp,
		}

		datakitConn.SetReadLimit(readLimit)
		_, bytes, err := datakitConn.ReadMessage()
		readLimit = maxLogMessageBytes
		if err != nil {
			select {
			case <-doneClosed:
				return nil
			default:
			}
			l.Warnf("failed to read message: %s, exit", err.Error())
			return fmt.Errorf("get log failed: %w", err)
		}
		if err := json.Unmarshal(bytes, &dest); err != nil {
			l.Errorf("failed to unmarshal message: %s", err.Error())
			return errors.New("get log failed")
		}

		if action != dest.Action {
			l.Errorf("message action not match: %s, %s", action, dest.Action)
			return errors.New("get log failed")
		}

		if !resp.Success {
			l.Warnf("failed to get log data: %s", resp.Message)
			return &logStreamError{code: resp.ErrorCode, message: "get log failed: " + resp.Message}
		}

		data := []byte{}
		var chunkStart *int64
		if len(raw) > 0 && raw[0] == '{' && useFrames {
			var packet struct {
				logStreamFrame
				Data []byte `json:"data"`
			}
			if err := json.Unmarshal(raw, &packet); err != nil {
				return err
			}
			if packet.Protocol != "dca-log-v1" {
				return errors.New("invalid log frame protocol")
			}
			if packet.Kind == "page" {
				packet.Text = sensitive.RedactLogString(packet.Text)
				if err := frontConn.WriteJSON(packet.logStreamFrame); err != nil {
					return nil
				}
				continue
			}
			if packet.Kind != "chunk" {
				return errors.New("invalid log frame kind")
			}
			data = packet.Data
			chunkStart = &packet.Start
		} else if err := json.Unmarshal(raw, &data); err != nil {
			return err
		}
		// Both wire formats carry byte chunks that can split a credential.
		var text string
		var offsets []int64
		if chunkStart != nil {
			text, offsets, err = lineFramer.pushAt(data, *chunkStart)
		} else {
			text, err = lineFramer.push(data)
		}
		if err != nil {
			return err
		}
		if text == "" {
			continue
		}
		if useFrames {
			err = frontConn.WriteJSON(logStreamFrame{Protocol: "dca-log-v1", Kind: "lines", Text: text, Offsets: offsets})
		} else {
			err = frontConn.WriteMessage(websocket.TextMessage, []byte(text))
		}
		if err != nil {
			return nil
		}
	}
}

func getHandler(action string) gin.HandlerFunc {
	// register action handler
	if ActionHandlerMap[action] == nil {
		ActionHandlerMap[action] = getActionHandler(action)
	}

	return func(ctx *gin.Context) {
		h := newHandler(ctx)
		datakit := h.getDatakit()
		if datakit == nil {
			h.fatal(400, "datakit not found")
			return
		}
		if datakit.OS == "aix" && action != ws.RestartDatakitAction && action != ws.UpgradeDatakitAction &&
			action != ws.GetDatakitConfigAction && action != ws.SaveDatakitConfigAction {
			h.fatal(400, "action is not supported by DataKit AIX")
			return
		}
		res, err := Manager.Action(action, datakit, ctx)
		if err != nil {
			if errors.Is(err, ErrDatakitOffline) {
				h.fail(http.StatusBadRequest, "datakit.offline", err.Error())
				return
			}
			h.fatal(500, err.Error())
			return
		}
		h.send(res)
	}
}

// datakitListItem is a datakit row plus its live session state: the web UI only
// enables the management actions when the datakit is really connected.
type datakitListItem struct {
	*ws.DataKit
	Alive              bool     `json:"alive"`
	Collectors         []string `json:"collectors"`
	InventoryUpdatedAt int64    `json:"inventory_updated_at"`
}

func datakitListItems(rows []ws.DataKit) []datakitListItem {
	items := make([]datakitListItem, 0, len(rows))
	for i := range rows {
		items = append(items, datakitListItem{
			DataKit: &rows[i],
			Alive:   hasLiveDatakit(rows[i].ConnID),
		})
	}

	return withCollectorInventories(items)
}

func datakitListItemsPtr(rows []*ws.DataKit) []datakitListItem {
	items := make([]datakitListItem, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}

		items = append(items, datakitListItem{
			DataKit: row,
			Alive:   hasLiveDatakit(row.ConnID),
		})
	}

	return withCollectorInventories(items)
}

// hasLiveDatakit reports whether the datakit has a live websocket session.
func hasLiveDatakit(connID string) bool {
	if connID == "" {
		return false
	}

	_, ok := Manager.getClient(connID)
	return ok
}

// datakitHandler is the handler for datakit related actions.
func datakitHandler(action string) gin.HandlerFunc {
	return getHandler(action)
}

type fieldValue struct {
	Value string `db:"value"`
}

type globalHostTagValue struct {
	Key   string `db:"key"`
	Value string `db:"value"`
}

func datakitSearchValueHandler(c *gin.Context) {
	h := newHandler(c)

	workspaceUUID, err := c.Cookie(cookieWorkspaceUUID)
	if err != nil || workspaceUUID == "" {
		h.fatal(400, "workspace_uuid not found")
		return
	}

	condition, err := agentTypeCondition(requestAgentType(c))
	if err != nil {
		h.fatal(400, err.Error())
		return
	}
	searchValues := map[string][]string{}

	// get host and os values

	fields := []string{"host_name", "os", "version"}

	for _, field := range fields {
		res := []fieldValue{}
		if err := datakitDB.Select(
			fmt.Sprintf("select distinct %s as value from datakit where workspace_uuid=? and %s", field, condition),
			&res, workspaceUUID); err != nil {
			l.Errorf("failed to query %s: %s", field, err.Error())
			h.fatal(500, fmt.Sprintf("failed to query %s", field))
			return
		}

		for _, v := range res {
			searchValues[field] = append(searchValues[field], v.Value)
		}
	}

	// get global tags values
	globalHostTagsRes := []globalHostTagValue{}
	if err := datakitDB.Select("select distinct t.key,value from global_host_tags,json_each(global_host_tags.tags) as t where workspace_uuid=? and conn_id in (select conn_id from datakit where "+condition+")",
		&globalHostTagsRes, workspaceUUID); err != nil {
		l.Errorf("failed to query tag: %s", err.Error())
		h.fatal(500, "failed to query tag")
		return
	}

	tags := map[string]map[string]string{}

	for _, v := range globalHostTagsRes {
		if _, ok := tags[v.Key]; !ok {
			tags[v.Key] = map[string]string{}
		}
		tags[v.Key][v.Value] = ""
	}

	for k, v := range tags {
		if _, ok := searchValues[k]; !ok {
			searchValues[k] = []string{}
			for k1 := range v {
				searchValues[k] = append(searchValues[k], k1)
			}
		}
	}

	h.success(searchValues)
}

func datakitByIDHandler(c *gin.Context) {
	h := newHandler(c)
	idStr := c.Query("ids")

	workspaceUUID, err := c.Cookie(cookieWorkspaceUUID)
	if err != nil || workspaceUUID == "" {
		h.fatal(400, "workspace_uuid not found")
		return
	}

	var res []*ws.DataKit
	if connIDs := c.Query("conn_ids"); connIDs != "" {
		res, err = getDatakitsByConnection(connIDs, workspaceUUID, requestAgentType(c))
	} else {
		res, err = getDatakits(idStr, workspaceUUID, requestAgentType(c))
	}
	if err != nil {
		l.Errorf("failed to query datakit list: %s", err.Error())
		h.fatal(500, "failed to query datakit list")
		return
	}

	h.success(datakitListItemsPtr(res))
}

// Host list and detail responses share the same public database columns.
const datakitDisplayColumns = `id,runtime_id,arch,host_name,os,version,
	ip,start_time,run_in_container,run_mode,usage_cores,conn_id,
	updated_at,workspace_uuid,status,url,global_host_tags`

func getDatakits(idStr, workspaceUUID string, agentTypes ...string) ([]*ws.DataKit, error) {
	query := "select " + datakitDisplayColumns + " from datakit where workspace_uuid=?"

	values := []interface{}{workspaceUUID}
	if len(agentTypes) > 0 {
		condition, err := agentTypeCondition(agentTypes[0])
		if err != nil {
			return nil, err
		}
		query += " and " + condition
	}

	if idStr != "all" {
		ids := strings.Split(idStr, ",")
		inPlaceholder := []string{}
		for _, id := range ids {
			inPlaceholder = append(inPlaceholder, "?")
			values = append(values, id)
		}

		query += fmt.Sprintf(" and id in (%s)", strings.Join(inPlaceholder, ","))
	}

	res := []*ws.DataKit{}

	if err := datakitDB.Select(
		query, &res,
		values...); err != nil {
		l.Errorf("failed to query datakit list : %s", err.Error())
		return nil, fmt.Errorf("failed to query datakit list: %w", err)
	}
	return res, nil
}

var operationMap = map[string]string{
	"reload":  ws.ReloadDatakitAction,
	"upgrade": ws.UpgradeDatakitAction,
}

func datakitOperationHandler(c *gin.Context) {
	h := newHandler(c)
	operationType := c.Params.ByName("type")

	action, ok := operationMap[operationType]

	if !ok {
		h.fatal(http.StatusBadRequest, fmt.Sprintf("invalid operation type: %s", operationType))
		return
	}

	idStr := c.Query("ids")
	// Legacy ids=all ignored the caller's filters and could operate on the
	// entire workspace. Bulk callers must resolve and freeze explicit targets.
	if idStr == "" || idStr == "all" {
		h.fatal(http.StatusBadRequest, "explicit target host IDs are required")
		return
	}
	workspaceUUID, err := c.Cookie(cookieWorkspaceUUID)
	if err != nil || workspaceUUID == "" {
		h.fatal(http.StatusBadRequest, "workspace_uuid not found")
		return
	}

	datakits, err := getDatakits(idStr, workspaceUUID, requestAgentType(c))
	if err != nil {
		h.fatal(http.StatusInternalServerError, fmt.Sprintf("failed to query datakit list: %s", err.Error()))
		return
	}

	for _, dk := range datakits {
		if !isOperationAllowed(dk.Status) {
			l.Infof("Operation is not allowed, current status is %s", dk.Status.String())
			continue
		}
		operationAction := action
		if dk.OS == "aix" && operationType == "reload" {
			operationAction = ws.RestartDatakitAction
		}
		if _, err := Manager.Action(operationAction, dk, c); err != nil {
			h.fatal(http.StatusInternalServerError, fmt.Sprintf("failed to %s datakit: %s", action, err.Error()))
			return
		}
	}

	h.success()
}

type filterParam struct {
	Relation string       `json:"relation"`
	Items    []filterItem `json:"items"`
}

type filterItem struct {
	Field    string   `json:"field"`
	Operator string   `json:"operator"`
	Value    []string `json:"value"`
}

var globalHostTagFieldRegexp = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func isGlobalHostTagFilterField(field string) bool {
	return globalHostTagFieldRegexp.MatchString(field)
}

// Keep sorting in the database so page boundaries follow the same global order.
// Only fixed SQL fragments can be selected by query parameters.
func datakitListOrder(sortBy, sortOrder string) (string, error) {
	if sortBy == "" {
		sortBy = "id"
	}
	if sortOrder == "" {
		sortOrder = "asc"
	}
	sortOrder = strings.ToLower(sortOrder)
	if sortOrder != "asc" && sortOrder != "desc" {
		return "", fmt.Errorf("invalid sort direction")
	}
	column := ""
	switch sortBy {
	case "id":
		column = "id"
	case "host_name":
		column = "host_name collate nocase"
	case "updated_at":
		column = "updated_at"
	default:
		return "", fmt.Errorf("invalid sort field")
	}
	order := column + " " + sortOrder
	if sortBy != "id" {
		order += ", id " + sortOrder
	}
	return order, nil
}

// datakitListHandler is the handler for datakit list.
func datakitListHandler(c *gin.Context) {
	h := newHandler(c)
	var sql, whereSQL string

	pageIndexNum := 1
	pageSizeNum := 10
	totalCount := 0
	res := []ws.DataKit{}
	totalRes := []int{}

	pageIndex := c.Query("pageIndex")
	pageSize := c.Query("pageSize")

	workspaceUUID, err := c.Cookie(cookieWorkspaceUUID)
	if err != nil || workspaceUUID == "" {
		h.fatal(400, "workspace_uuid not found")
		return
	}

	if pageIndex != "" {
		if v, err := strconv.Atoi(pageIndex); err == nil {
			pageIndexNum = v
		}
	}

	if pageSize != "" {
		if v, err := strconv.Atoi(pageSize); err == nil {
			pageSizeNum = min(max(v, 1), maxDatakitPageSize)
		}
	}

	if pageIndexNum < 1 {
		pageIndexNum = 1
	}

	filter := c.Query("filter")
	search := c.Query("search")
	orderSQL, err := datakitListOrder(c.Query("sortBy"), c.Query("sortOrder"))
	if err != nil {
		h.fatal(400, err.Error())
		return
	}

	whereSQL, whereValues, err := getWhereSQL(workspaceUUID, filter, search, requestAgentType(c))
	if err != nil {
		h.failHostFilter(err)
		return
	}

	var aixRows []int
	if err := datakitDB.Select("select count(*) from datakit where workspace_uuid=? and os='aix' and updated_at > ?",
		&aixRows, workspaceUUID, time.Now().Add(-maxUpdatedAtInterval).UnixMilli()); err != nil {
		h.fatal(500, "failed to query AIX presence")
		return
	}

	// at least one condition, eg workspace_uuid
	if whereSQL == "" {
		goto end
	}

	// get total number
	sql = fmt.Sprintf("select count(*) total from datakit %s", whereSQL)

	if err := datakitDB.Select(sql, &totalRes, whereValues...); err != nil {
		l.Errorf("failed to query datakit list total: %s", err.Error())
		h.fatal(500, "failed to query datakit list total")
		return
	} else if len(totalRes) == 1 {
		totalCount = totalRes[0]
	}

	if totalCount != 0 {
		sql := fmt.Sprintf("select %s from datakit %s order by %s limit %d offset %d",
			datakitDisplayColumns, whereSQL, orderSQL, pageSizeNum, (pageIndexNum-1)*pageSizeNum)

		err := datakitDB.Select(sql, &res, whereValues...)
		if err != nil {
			l.Errorf("failed to query datakit list: %s", err.Error())
			h.fatal(500, "failed to query datakit list")
			return
		}
	}

end:
	h.success(pageContent{
		HasAIX: len(aixRows) > 0 && aixRows[0] > 0,
		Data:   datakitListItems(res),
		PageInfo: pageInfo{
			Count:      len(res),
			PageIndex:  pageIndexNum,
			PageSize:   pageSizeNum,
			TotalCount: totalCount,
		},
	})
}

func getWhereSQL(workspaceUUID, filter, search string, agentTypes ...string) (string, []any, error) {
	return hostWhereSQL(workspaceUUID, filter, search, agentTypes...)
}
