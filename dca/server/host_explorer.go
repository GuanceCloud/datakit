// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

type collectorInventory struct {
	ConnID    string `db:"conn_id"`
	Inputs    string `db:"inputs"`
	UpdatedAt int64  `db:"updated_at"`
}

var errInvalidHostRegexp = errors.New("invalid regular expression")

func (h *handler) failHostFilter(err error) {
	if errors.Is(err, errInvalidHostRegexp) {
		h.fail(http.StatusBadRequest, "params.filter.invalid_regex", errInvalidHostRegexp.Error())
		return
	}
	h.fatal(http.StatusBadRequest, err.Error())
}

// A registration replaces the DB row, but the connection identity remains
// stable across a restart. Resolve it only within the authenticated workspace.
func getDatakitsByConnection(connIDs, workspace string, agentTypes ...string) ([]*ws.DataKit, error) {
	ids := strings.Split(connIDs, ",")
	if len(ids) > 100 {
		return nil, fmt.Errorf("too many connection identities")
	}
	args := []any{workspace}
	for _, id := range ids {
		if id == "" || len(id) > 256 {
			return nil, fmt.Errorf("invalid connection identity")
		}
		args = append(args, id)
	}
	rows := []*ws.DataKit{}
	condition := ""
	if len(agentTypes) > 0 {
		predicate, err := agentTypeCondition(agentTypes[0])
		if err != nil {
			return nil, err
		}
		condition = " AND " + predicate
	}
	err := datakitDB.Select("SELECT "+datakitDisplayColumns+" FROM datakit WHERE workspace_uuid=? AND conn_id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")"+condition, &rows, args...)
	return rows, err
}

func (db *DB) updateCollectorInventory(dk *ws.DataKit) error {
	return updateCollectorInventory(db.db, dk)
}

func updateCollectorInventory(exec sqlx.Execer, dk *ws.DataKit) error {
	if dk.EnabledInputs == nil {
		// Older DKs omit this field. Preserve a stats-derived inventory rather
		// than deleting it on every metadata push; [] still means known empty.
		return nil
	}
	data, err := json.Marshal(dk.EnabledInputs)
	if err != nil {
		return err
	}
	_, err = exec.Exec("insert or replace into collector_inventory(conn_id,workspace_uuid,inputs,updated_at) values(?,?,?,?)",
		dk.ConnID, dk.WorkspaceUUID, string(data), time.Now().UnixMilli())
	return err
}

// Built-in fields and tag keys have separate namespaces. json_each compares tag
// keys as bound values, including punctuation and keys that collide with columns.
func hostFieldExpression(field string) (string, []any, error) {
	switch field {
	case "host_name", "os", "version", "status", "run_in_container":
		return "CAST(" + field + " AS TEXT)", nil, nil
	}
	if strings.HasPrefix(field, "tag:") {
		key := strings.TrimPrefix(field, "tag:")
		if key == "" || len(key) > 512 {
			return "", nil, fmt.Errorf("invalid tag key")
		}
		return "(SELECT CAST(j.value AS TEXT) FROM json_each(CASE WHEN json_valid(datakit.global_host_tags) THEN datakit.global_host_tags ELSE '{}' END) j WHERE j.key=? LIMIT 1)", []any{key}, nil
	}
	if !isGlobalHostTagFilterField(field) {
		return "", nil, fmt.Errorf("invalid field name %s", field)
	}
	return hostFieldExpression("tag:" + field)
}

func hostWhereSQL(workspaceUUID, filter, search string, agentTypes ...string) (string, []any, error) {
	parts := []string{"datakit.workspace_uuid=?", "datakit.updated_at>?"}
	args := []any{workspaceUUID, time.Now().Add(-maxUpdatedAtInterval).UnixMilli()}
	if len(agentTypes) > 0 {
		condition, err := agentTypeCondition(agentTypes[0])
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, condition)
	}
	if search != "" {
		parts = append(parts, "(host_name LIKE ? OR ip LIKE ?)")
		args = append(args, "%"+search+"%", "%"+search+"%")
	}
	if filter != "" {
		var param filterParam
		if err := json.Unmarshal([]byte(filter), &param); err != nil {
			return "", nil, fmt.Errorf("invalid field filter: %w", err)
		}
		if param.Relation != "and" && param.Relation != "or" {
			return "", nil, fmt.Errorf("invalid field relation %s", param.Relation)
		}
		if len(param.Items) > 50 {
			return "", nil, fmt.Errorf("too many filter conditions")
		}
		conditions := []string{}
		for _, item := range param.Items {
			if len(item.Value) == 0 || len(item.Value) > 200 {
				return "", nil, fmt.Errorf("invalid field values")
			}
			expression, fieldArgs, err := hostFieldExpression(item.Field)
			if item.Field == "collectors" {
				expression = "value"
				fieldArgs = nil
				err = nil
			}
			if err != nil {
				return "", nil, err
			}
			operator := ""
			switch item.Operator {
			case "in":
				operator = "IN"
			case "not_in":
				operator = "NOT IN"
			case "match":
				operator = "REGEXP"
			case "not_match":
				operator = "NOT REGEXP"
			default:
				return "", nil, fmt.Errorf("invalid operator %s", item.Operator)
			}
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(item.Value)), ",")
			comparison := expression + " " + operator + " (" + placeholders + ")"
			comparisonArgs := append([]any{}, fieldArgs...)
			if item.Operator == "match" || item.Operator == "not_match" {
				terms := make([]string, 0, len(item.Value))
				comparisonArgs = nil
				join := " OR "
				if item.Operator == "not_match" && item.Field != "collectors" {
					join = " AND "
				}
				if item.Field == "collectors" {
					operator = "REGEXP"
				}
				for _, value := range item.Value {
					if _, err := regexp.Compile(value); err != nil {
						return "", nil, errInvalidHostRegexp
					}
					terms = append(terms, expression+" "+operator+" ?")
					comparisonArgs = append(comparisonArgs, fieldArgs...)
					comparisonArgs = append(comparisonArgs, value)
				}
				// A positive rule accepts any value; a negative rule excludes all values.
				comparison = "(" + strings.Join(terms, join) + ")"
			} else {
				for _, value := range item.Value {
					comparisonArgs = append(comparisonArgs, value)
				}
			}
			if item.Field == "collectors" {
				// Negative inventory filters require a known inventory; unknown is not empty.
				positive := strings.ReplaceAll(strings.ReplaceAll(comparison, "NOT IN", "IN"), "NOT REGEXP", "REGEXP")
				exists := "EXISTS (SELECT 1 FROM collector_inventory ci, json_each(ci.inputs) WHERE ci.conn_id=datakit.conn_id AND ci.workspace_uuid=datakit.workspace_uuid AND " + positive + ")"
				if item.Operator == "not_in" || item.Operator == "not_match" {
					exists = "EXISTS (SELECT 1 FROM collector_inventory ci WHERE ci.conn_id=datakit.conn_id AND ci.workspace_uuid=datakit.workspace_uuid) AND NOT " + exists
				}
				comparison = exists
			}
			conditions = append(conditions, "("+comparison+")")
			args = append(args, comparisonArgs...)
		}
		if len(conditions) > 0 {
			parts = append(parts, "("+strings.Join(conditions, " "+strings.ToUpper(param.Relation)+" ")+")")
		}
	}
	return "WHERE " + strings.Join(parts, " AND "), args, nil
}

type facetOption struct {
	Value string `json:"value" db:"value"`
	Count int    `json:"count" db:"count"`
}

func datakitFacetsHandler(c *gin.Context) {
	h := newHandler(c)
	workspace, err := c.Cookie(cookieWorkspaceUUID)
	if err != nil || workspace == "" {
		h.fatal(400, "workspace_uuid not found")
		return
	}
	field := c.Query("field")
	filter := c.Query("filter")
	// Counts describe candidates after all the other conditions, not only values
	// that have already been selected for this same facet.
	if field != "" && filter != "" {
		var param filterParam
		if err := json.Unmarshal([]byte(filter), &param); err != nil {
			h.fatal(400, "invalid filter")
			return
		}
		items := []filterItem{}
		for _, item := range param.Items {
			if item.Field != field {
				items = append(items, item)
			}
		}
		param.Items = items
		encoded, err := json.Marshal(param)
		if err != nil {
			h.fatal(400, "invalid filter")
			return
		}
		filter = string(encoded)
	}
	where, args, err := hostWhereSQL(workspace, filter, c.Query("search"), requestAgentType(c))
	if err != nil {
		h.failHostFilter(err)
		return
	}
	source := ""
	values := []any{}
	if field == "" {
		source = "SELECT DISTINCT 'tag:' || j.key AS value, 0 AS count FROM datakit, json_each(CASE WHEN json_valid(datakit.global_host_tags) THEN datakit.global_host_tags ELSE '{}' END) j " + where
		source = "SELECT value, count FROM (" + source + " UNION SELECT 'status',0 UNION SELECT 'version',0 UNION SELECT 'os',0 UNION SELECT 'host_name',0 UNION SELECT 'run_in_container',0 UNION SELECT 'collectors',0)"
		values = append(values, args...)
	} else {
		expression, expressionArgs, err := hostFieldExpression(field)
		if field == "collectors" {
			source = "SELECT CAST(j.value AS TEXT) AS value, COUNT(DISTINCT datakit.id) AS count FROM datakit JOIN collector_inventory ci ON ci.conn_id=datakit.conn_id AND ci.workspace_uuid=datakit.workspace_uuid, json_each(ci.inputs) j " + where + " GROUP BY j.value"
			values = append(values, args...)
		} else {
			if err != nil {
				h.fatal(400, err.Error())
				return
			}
			source = "SELECT value,COUNT(*) AS count FROM (SELECT " + expression + " AS value FROM datakit " + where + ") WHERE value IS NOT NULL GROUP BY value"
			values = append(values, expressionArgs...)
			values = append(values, args...)
		}
	}
	query := "SELECT * FROM (" + source + ") WHERE instr(lower(value),lower(?))>0 ORDER BY count DESC,value LIMIT ? OFFSET ?"
	limit := 50
	if n, err := strconv.Atoi(c.Query("limit")); err == nil {
		limit = min(max(n, 1), 100)
	}
	offset := 0
	if n, err := strconv.Atoi(c.Query("offset")); err == nil {
		offset = max(n, 0)
	}
	values = append(values, c.Query("q"), limit+1, offset)
	rows := []facetOption{}
	if err := datakitDB.Select(query, &rows, values...); err != nil {
		l.Errorf("query host facets: %s", err)
		h.fatal(500, "failed to query host facets")
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	unknown := 0
	if field == "collectors" {
		if err := datakitDB.db.Get(&unknown, `SELECT COUNT(*) FROM datakit `+where+` AND NOT EXISTS
 (SELECT 1 FROM collector_inventory ci WHERE ci.conn_id=datakit.conn_id AND ci.workspace_uuid=datakit.workspace_uuid)`, args...); err != nil {
			h.fatal(500, "failed to query collector inventory coverage")
			return
		}
	}
	h.success(gin.H{"items": rows, "hasMore": more, "inventory_unknown_count": unknown})
}

// Resolve the complete filtered set in one query. The UI keeps these explicit
// IDs across page changes and sends only them to individual operation endpoints.
func datakitSelectionHandler(c *gin.Context) {
	h := newHandler(c)
	workspace, err := c.Cookie(cookieWorkspaceUUID)
	if err != nil || workspace == "" {
		h.fatal(400, "workspace_uuid not found")
		return
	}
	where, args, err := hostWhereSQL(workspace, c.Query("filter"), c.Query("search"), requestAgentType(c))
	if err != nil {
		h.failHostFilter(err)
		return
	}
	rows := []ws.DataKit{}
	if err := datakitDB.Select("SELECT "+datakitDisplayColumns+" FROM datakit "+where+" ORDER BY id LIMIT 5001", &rows, args...); err != nil {
		h.fatal(http.StatusInternalServerError, "failed to resolve host selection")
		return
	}
	if len(rows) > 5000 {
		h.fatal(400, "selection exceeds 5000 hosts; narrow the filters")
		return
	}
	h.success(datakitListItems(rows))
}

func withCollectorInventories(items []datakitListItem) []datakitListItem {
	if len(items) == 0 {
		return items
	}
	placeholders := []string{}
	args := []any{items[0].WorkspaceUUID}
	for _, item := range items {
		placeholders = append(placeholders, "?")
		args = append(args, item.ConnID)
	}
	rows := []collectorInventory{}
	if err := datakitDB.Select("SELECT conn_id,inputs,updated_at FROM collector_inventory WHERE workspace_uuid=? AND conn_id IN ("+strings.Join(placeholders, ",")+")", &rows, args...); err != nil {
		l.Errorf("read collector inventories: %s", err)
		return items
	}
	byID := map[string]collectorInventory{}
	for _, row := range rows {
		byID[row.ConnID] = row
	}
	for i := range items {
		if row, ok := byID[items[i].ConnID]; ok {
			if err := json.Unmarshal([]byte(row.Inputs), &items[i].Collectors); err == nil {
				items[i].InventoryUpdatedAt = row.UpdatedAt
			}
		}
	}
	return items
}
