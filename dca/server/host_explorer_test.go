// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestHostExplorerRegexpFilters(t *testing.T) {
	db := withTestDatakitDB(t)
	for _, sample := range []struct{ host, collector, workspace string }{
		{"alpha", "snmp", "workspace-1"},
		{"beta", "cpu", "workspace-1"},
		{"other", "disk", "workspace-1"},
		{"alpha", "snmp", "workspace-2"},
	} {
		dk := newTestDataKit(sample.host + sample.workspace)
		dk.HostName = sample.host
		dk.WorkspaceUUID = sample.workspace
		dk.GlobalHostTags = map[string]string{"env": sample.host}
		dk.EnabledInputs = []string{sample.collector}
		require.NoError(t, db.Insert(dk))
	}
	for _, field := range []string{"host_name", "tag:env", "collectors"} {
		for _, operator := range []string{"match", "not_match"} {
			t.Run(field+"/"+operator, func(t *testing.T) {
				values := []string{"^alpha$", "^beta$"}
				if field == "collectors" {
					values = []string{"^snmp$", "^cpu$"}
				}
				for _, patterns := range [][]string{values, {values[1], values[0]}} {
					filter, err := json.Marshal(filterParam{Relation: "and", Items: []filterItem{{Field: field, Operator: operator, Value: patterns}}})
					require.NoError(t, err)
					query := "/api/datakit/list?filter=" + url.QueryEscape(string(filter)) + "&pageSize=1&sortBy=host_name"
					ctx, rec := newGinTestContext(http.MethodGet, query, nil)
					addWorkspaceCookie(ctx)
					datakitListHandler(ctx)
					response := decodeDCAResponse(t, rec.Body.String())
					require.True(t, response.Success, rec.Body.String())
					content := response.Content.(map[string]interface{})
					want := []string{"alpha", "beta"}
					if operator == "not_match" {
						want = []string{"other"}
					}
					require.EqualValues(t, len(want), content["pageInfo"].(map[string]interface{})["totalCount"])
					require.Equal(t, want[0], content["data"].([]interface{})[0].(map[string]interface{})["host_name"])
					if len(want) > 1 {
						ctx, rec = newGinTestContext(http.MethodGet, query+"&pageIndex=2", nil)
						addWorkspaceCookie(ctx)
						datakitListHandler(ctx)
						response = decodeDCAResponse(t, rec.Body.String())
						require.True(t, response.Success, rec.Body.String())
						content = response.Content.(map[string]interface{})
						require.Equal(t, want[1], content["data"].([]interface{})[0].(map[string]interface{})["host_name"])
					}
					ctx, rec = newGinTestContext(http.MethodGet, "/api/datakit/selection?filter="+url.QueryEscape(string(filter)), nil)
					addWorkspaceCookie(ctx)
					datakitSelectionHandler(ctx)
					response = decodeDCAResponse(t, rec.Body.String())
					require.True(t, response.Success, rec.Body.String())
					names := []string{}
					for _, row := range response.Content.([]interface{}) {
						names = append(names, row.(map[string]interface{})["host_name"].(string))
					}
					require.ElementsMatch(t, want, names)
					// Candidate counts must use the same complete filter as the host list.
					ctx, rec = newGinTestContext(http.MethodGet, "/api/datakit/facets?field=status&filter="+url.QueryEscape(string(filter)), nil)
					addWorkspaceCookie(ctx)
					datakitFacetsHandler(ctx)
					response = decodeDCAResponse(t, rec.Body.String())
					require.True(t, response.Success, rec.Body.String())
					items := response.Content.(map[string]interface{})["items"].([]interface{})
					require.Len(t, items, 1)
					require.EqualValues(t, len(want), items[0].(map[string]interface{})["count"])
				}
			})
		}
	}
}

func TestHostExplorerRejectsInvalidRegexp(t *testing.T) {
	withTestDatakitDB(t)
	for _, field := range []string{"host_name", "tag:env", "collectors"} {
		for _, operator := range []string{"match", "not_match"} {
			for _, values := range [][]string{{"["}, {"^alpha", "["}} {
				filter, err := json.Marshal(filterParam{Relation: "and", Items: []filterItem{{Field: field, Operator: operator, Value: values}}})
				require.NoError(t, err)
				for _, endpoint := range []struct {
					path    string
					handler gin.HandlerFunc
				}{
					{"/api/datakit/list?", datakitListHandler},
					{"/api/datakit/selection?", datakitSelectionHandler},
					{"/api/datakit/facets?field=status&", datakitFacetsHandler},
				} {
					ctx, rec := newGinTestContext(http.MethodGet, endpoint.path+"filter="+url.QueryEscape(string(filter)), nil)
					addWorkspaceCookie(ctx)
					endpoint.handler(ctx)
					response := decodeDCAResponse(t, rec.Body.String())
					require.False(t, response.Success)
					require.Equal(t, http.StatusBadRequest, response.Code)
					require.Equal(t, "params.filter.invalid_regex", response.ErrorCode)
				}
			}
		}
	}
}

func TestHostExplorerFiltersAndFacets(t *testing.T) {
	db := withTestDatakitDB(t)
	for _, sample := range []struct{ conn, host, env, project, workspace string }{
		{"a", "sbc-alpha", "prod", "SBC", "workspace-1"},
		{"b", "sbc-beta", "stage", "SBC", "workspace-1"},
		{"c", "other", "test", "Other", "workspace-1"},
		{"d", "private", "prod", "SBC", "workspace-2"},
	} {
		dk := newTestDataKit(sample.conn)
		dk.HostName = sample.host
		dk.WorkspaceUUID = sample.workspace
		dk.GlobalHostTags = map[string]string{"env": sample.env, "project": sample.project, "version": "tag-version", "custom/key name": "quoted'value"}
		dk.EnabledInputs = []string{"snmp", "cpu"}
		require.NoError(t, db.Insert(dk))
	}
	filter := func(relation string, items ...filterItem) string {
		b, err := json.Marshal(filterParam{Relation: relation, Items: items})
		require.NoError(t, err)
		return string(b)
	}
	query := func(raw string) map[string]interface{} {
		ctx, rec := newGinTestContext(http.MethodGet, raw, nil)
		addWorkspaceCookie(ctx)
		datakitFacetsHandler(ctx)
		res := decodeDCAResponse(t, rec.Body.String())
		require.True(t, res.Success, rec.Body.String())
		return res.Content.(map[string]interface{})
	}
	applied := filter("and", filterItem{Field: "tag:env", Operator: "in", Value: []string{"prod"}}, filterItem{Field: "tag:project", Operator: "in", Value: []string{"SBC"}})
	candidates := query("/api/datakit/facets?field=tag:env&filter=" + url.QueryEscape(applied) + "&limit=1")
	require.True(t, candidates["hasMore"].(bool))
	first := candidates["items"].([]interface{})[0].(map[string]interface{})
	require.EqualValues(t, 1, first["count"])
	second := query("/api/datakit/facets?field=tag:env&filter=" + url.QueryEscape(applied) + "&limit=1&offset=1")
	require.False(t, second["hasMore"].(bool))
	require.Len(t, second["items"].([]interface{}), 1)
	collectors := query("/api/datakit/facets?field=collectors&q=snmp&search=sbc")
	require.EqualValues(t, 2, collectors["items"].([]interface{})[0].(map[string]interface{})["count"])
	keys := query("/api/datakit/facets?q=custom")
	require.Equal(t, "tag:custom/key name", keys["items"].([]interface{})[0].(map[string]interface{})["value"])
	cases := []struct {
		name, filter string
		count        int
	}{
		{"multi-values-and", filter("and", filterItem{"tag:env", "in", []string{"prod", "stage"}}, filterItem{"tag:project", "in", []string{"SBC"}}), 2},
		{"or-with-missing-tag", filter("or", filterItem{"tag:missing", "in", []string{"x"}}, filterItem{"tag:env", "in", []string{"stage"}}), 1},
		{"tag-column-collision", filter("and", filterItem{"tag:version", "in", []string{"tag-version"}}), 3},
		{"arbitrary-key", filter("and", filterItem{"tag:custom/key name", "in", []string{"quoted'value"}}), 3},
		{"collector-filter", filter("and", filterItem{"collectors", "in", []string{"snmp"}}), 3},
		{"empty-filter", filter("and"), 3},
		{"value-injection", filter("and", filterItem{"tag:env", "in", []string{"prod') OR 1=1 --"}}), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			where, args, err := getWhereSQL("workspace-1", tc.filter, "")
			require.NoError(t, err)
			rows := []ws.DataKit{}
			require.NoError(t, db.Select("SELECT * FROM datakit "+where, &rows, args...))
			require.Len(t, rows, tc.count)
		})
	}
	ctx, rec := newGinTestContext(http.MethodGet, "/api/datakit/selection?search=sbc&filter="+url.QueryEscape(applied), nil)
	addWorkspaceCookie(ctx)
	datakitSelectionHandler(ctx)
	response := decodeDCAResponse(t, rec.Body.String())
	require.True(t, response.Success)
	selected := response.Content.([]interface{})
	require.Len(t, selected, 1)
	require.Equal(t, "sbc-alpha", selected[0].(map[string]interface{})["host_name"])
	require.Len(t, selected[0].(map[string]interface{})["collectors"].([]interface{}), 2)
}

func TestHostExplorerUnknownInventoryAndMissingTags(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("unknown")
	dk.GlobalHostTags = map[string]string{"env": ""}
	require.NoError(t, db.Insert(dk))
	dk2 := newTestDataKit("known-empty")
	dk2.EnabledInputs = []string{}
	dk2.GlobalHostTags = map[string]string{}
	require.NoError(t, db.Insert(dk2))
	for _, tc := range []struct {
		filter string
		count  int
	}{
		{`{"relation":"and","items":[{"field":"tag:env","operator":"in","value":[""]}]}`, 1},
		{`{"relation":"and","items":[{"field":"collectors","operator":"not_in","value":["snmp"]}]}`, 1},
		{`{"relation":"and","items":[{"field":"collectors","operator":"not_match","value":["^snmp$","^cpu$"]}]}`, 1},
	} {
		where, args, err := getWhereSQL("workspace-1", tc.filter, "")
		require.NoError(t, err)
		rows := []ws.DataKit{}
		require.NoError(t, db.Select("SELECT * FROM datakit "+where, &rows, args...))
		require.Len(t, rows, tc.count)
	}
}

func TestHostExplorerTracksStableIdentityAfterRegistration(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("stable-restart-identity")
	dk.StartTime = 100
	require.NoError(t, db.Insert(dk))
	before, err := db.Find(dk)
	require.NoError(t, err)
	dk.StartTime = 200
	require.NoError(t, db.ForceUpdate(dk))
	after, err := db.Find(dk)
	require.NoError(t, err)
	require.NotEqual(t, before.ID, after.ID)
	rows, err := getDatakitsByConnection(dk.ConnID, "workspace-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, after.ID, rows[0].ID)
	require.EqualValues(t, 200, rows[0].StartTime)
	hidden, err := getDatakitsByConnection(dk.ConnID, "another-workspace")
	require.NoError(t, err)
	require.Empty(t, hidden)
	ctx, rec := newGinTestContext(http.MethodGet, "/api/datakit/listByID?conn_ids="+url.QueryEscape(dk.ConnID), nil)
	addWorkspaceCookie(ctx)
	datakitByIDHandler(ctx)
	response := decodeDCAResponse(t, rec.Body.String())
	require.True(t, response.Success)
	require.Equal(t, after.ID, response.Content.([]interface{})[0].(map[string]interface{})["id"])
}
