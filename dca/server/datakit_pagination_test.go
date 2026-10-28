// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestDatakitListPagesHaveDistinctRowsAndConsistentTotals(t *testing.T) {
	db := withTestDatakitDB(t)
	for i := 0; i < 13; i++ {
		host := newTestDataKit(fmt.Sprintf("pagination-%02d", i))
		host.HostName = fmt.Sprintf("host-%02d", 13-i)
		require.NoError(t, db.Insert(host))
	}
	seen := map[string]bool{}
	var previousID int
	for page := 1; page <= 4; page++ {
		ctx, recorder := newGinTestContext(http.MethodGet, fmt.Sprintf("/api/datakit/list?pageIndex=%d&pageSize=5", page), nil)
		addWorkspaceCookie(ctx)
		datakitListHandler(ctx)
		var response struct {
			Success bool `json:"success"`
			Content struct {
				Data []ws.DataKit `json:"data"`
				Info pageInfo     `json:"pageInfo"`
			} `json:"content"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success)
		require.Equal(t, page, response.Content.Info.PageIndex)
		require.Equal(t, 5, response.Content.Info.PageSize)
		require.Equal(t, 13, response.Content.Info.TotalCount)
		require.Equal(t, []int{5, 5, 3, 0}[page-1], len(response.Content.Data))
		require.Equal(t, len(response.Content.Data), response.Content.Info.Count)
		for _, host := range response.Content.Data {
			require.False(t, seen[host.ID], "host repeated across pages: %s", host.ID)
			seen[host.ID] = true
			var id int
			_, err := fmt.Sscan(host.ID, &id)
			require.NoError(t, err)
			require.Greater(t, id, previousID)
			previousID = id
		}
	}
	require.Len(t, seen, 13)
	ctx, recorder := newGinTestContext(http.MethodGet, "/api/datakit/list?pageIndex=2&pageSize=5&search="+url.QueryEscape("host-0"), nil)
	addWorkspaceCookie(ctx)
	datakitListHandler(ctx)
	response := decodeDCAResponse(t, recorder.Body.String())
	require.True(t, response.Success)
	content := response.Content.(map[string]interface{})
	require.Len(t, content["data"].([]interface{}), 4)
	require.EqualValues(t, 9, content["pageInfo"].(map[string]interface{})["totalCount"])
}

func TestDatakitSortingAcrossPageBoundaries(t *testing.T) {
	db := withTestDatakitDB(t)
	names := []string{"zulu", "beta", "Alpha", "alpha", "Beta"}
	timestamps := []int64{200, 100, 300, 300, 100}
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i, name := range names {
		host := newTestDataKit(fmt.Sprintf("sort-%d", i))
		host.HostName = name
		require.NoError(t, db.Insert(host))
		_, err := db.Exec("update datakit set updated_at=? where conn_id=?", base+timestamps[i], host.ConnID)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		field, direction string
		want             []string
	}{
		{"host_name", "asc", []string{"Alpha", "alpha", "beta", "Beta", "zulu"}},
		{"host_name", "desc", []string{"zulu", "Beta", "beta", "alpha", "Alpha"}},
		{"updated_at", "asc", []string{"beta", "Beta", "zulu", "Alpha", "alpha"}},
		{"updated_at", "desc", []string{"alpha", "Alpha", "zulu", "Beta", "beta"}},
		{"id", "asc", names},
		{"id", "desc", []string{"Beta", "alpha", "Alpha", "beta", "zulu"}},
	} {
		t.Run(tc.field+"_"+tc.direction, func(t *testing.T) {
			got := []string{}
			seen := map[string]bool{}
			for page := 1; page <= 3; page++ {
				ctx, recorder := newGinTestContext(http.MethodGet, fmt.Sprintf("/api/datakit/list?pageIndex=%d&pageSize=2&sortBy=%s&sortOrder=%s", page, tc.field, tc.direction), nil)
				addWorkspaceCookie(ctx)
				datakitListHandler(ctx)
				response := decodeDCAResponse(t, recorder.Body.String())
				require.True(t, response.Success)
				content := response.Content.(map[string]interface{})
				require.EqualValues(t, 5, content["pageInfo"].(map[string]interface{})["totalCount"])
				for _, item := range content["data"].([]interface{}) {
					row := item.(map[string]interface{})
					id := row["id"].(string)
					require.False(t, seen[id])
					seen[id] = true
					got = append(got, row["host_name"].(string))
				}
			}
			require.Equal(t, tc.want, got)
		})
	}
	for _, query := range []string{"sortBy=ip", "sortBy=id%3Bdrop%20table%20datakit", "sortBy=host_name&sortOrder=desc%3Bselect%201"} {
		ctx, recorder := newGinTestContext(http.MethodGet, "/api/datakit/list?"+query, nil)
		addWorkspaceCookie(ctx)
		datakitListHandler(ctx)
		require.False(t, decodeDCAResponse(t, recorder.Body.String()).Success)
	}
	var count []int
	require.NoError(t, db.Select("select count(*) from datakit", &count))
	require.Equal(t, []int{5}, count)
}
