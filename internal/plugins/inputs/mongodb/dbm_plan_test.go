// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mongodb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func mongoDBPlanTestDocument(t *testing.T, value string) bson.D {
	t.Helper()
	var result bson.D
	require.NoError(t, bson.UnmarshalExtJSON([]byte(value), false, &result))
	return result
}

func mongoDBPlanTestQuerySample(t *testing.T) mongoDBQuerySample {
	t.Helper()
	return mongoDBQuerySample{
		databaseName: "shop",
		collection:   "orders",
		operation:    "query",
		command: mongoDBPlanTestDocument(
			t,
			`{"find":"orders","filter":{"customer":"secret"},"$db":"shop"}`,
		),
		normalizedQueryHash: "query-hash",
		querySignature:      "native-query-signature",
		statement:           `{"find":"orders","filter":{"customer":"?"}}`,
		timestamp:           time.Unix(1700000000, 0),
		source:              "activity",
	}
}

func TestMongoDBPlanSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		database string
		op       string
		command  string
		allowed  bool
	}{
		{
			"find",
			"shop",
			"query",
			`{"find":"orders","filter":{"x":1}}`,
			true,
		},
		{
			"aggregate",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[{"$match":{"x":1}}]}`,
			true,
		},
		{
			"count",
			"shop",
			"command",
			`{"count":"orders","query":{"x":1}}`,
			true,
		},
		{
			"distinct",
			"shop",
			"command",
			`{"distinct":"orders","key":"x"}`,
			true,
		},
		{
			"write",
			"shop",
			"update",
			`{"update":"orders"}`,
			false,
		},
		{
			"findAndModify",
			"shop",
			"command",
			`{"findAndModify":"orders","remove":true}`,
			true,
		},
		{
			"getMore",
			"shop",
			"getmore",
			`{"getMore":1,"collection":"orders"}`,
			false,
		},
		{
			"own explain",
			"shop",
			"command",
			`{"explain":{"find":"orders"}}`,
			false,
		},
		{
			"system DB",
			"admin",
			"command",
			`{"find":"orders"}`,
			false,
		},
		{
			"system collection",
			"shop",
			"query",
			`{"find":"system.profile"}`,
			true,
		},
		{
			"database mismatch",
			"shop",
			"query",
			`{"find":"orders","$db":"other"}`,
			true,
		},
		{
			"truncated",
			"shop",
			"query",
			`{"find":"orders","$truncated":"query too long"}`,
			true,
		},
		{
			"no command",
			"shop",
			"query",
			`{}`,
			false,
		},
		{
			"database aggregate",
			"shop",
			"command",
			`{"aggregate":1,"pipeline":[]}`,
			true,
		},
		{
			"out",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[{"$out":"copy"}]}`,
			true,
		},
		{
			"merge",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[{"$merge":"copy"}]}`,
			true,
		},
		{
			"nested pipeline",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[{"$facet":{"nested":[{"$sample":{"size":1}}]}}]}`,
			true,
		},
		{
			"nested command keys",
			"shop",
			"query",
			`{"find":"orders","filter":{"profile":1,"pipeline":[{"$sample":{"size":1}}]}}`,
			true,
		},
		{
			"empty pipeline stages",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[null,1,{}, {"$match":{"x":1}}]}`,
			true,
		},
		{
			"javascript",
			"shop",
			"query",
			`{"find":"orders","filter":{"$where":"sleep(1000)"}}`,
			true,
		},
		{
			"change stream",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[{"$changeStream":{}}]}`,
			true,
		},
		{
			"current op",
			"shop",
			"command",
			`{"aggregate":"orders","pipeline":[{"$currentOp":{}}]}`,
			false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(
				t,
				tc.allowed,
				mongoDBExplainable(
					tc.database,
					tc.op,
					mongoDBPlanTestDocument(
						t,
						tc.command,
					),
				),
			)
		})
	}
}

func TestMongoDBPlanSelectionExclusions(t *testing.T) {
	command := mongoDBPlanTestDocument(t, `{"find":"orders"}`)
	for _, database := range []string{"", "admin", "config", "local"} {
		t.Run("database/"+database, func(t *testing.T) {
			assert.False(t, mongoDBExplainable(database, "query", command))
		})
	}
	for _, operation := range []string{"", "none", "insert", "update", "getmore", "killcursors", "remove"} {
		t.Run("operation/"+operation, func(t *testing.T) {
			assert.False(t, mongoDBExplainable("shop", operation, command))
		})
	}
	for _, key := range []string{
		"getMore", "insert", "update", "delete", "explain", "profile", "listCollections", "listDatabases",
		"listIndexes", "dbStats", "createIndexes", "shardCollection", "serverStatus",
	} {
		t.Run("command/"+key, func(t *testing.T) {
			command := bson.D{
				{
					Key:   "$db",
					Value: "shop",
				},
				{
					Key:   key,
					Value: 1,
				},
			}
			assert.False(t, mongoDBExplainable("shop", "command", command))
		})
	}
	for _, stage := range []string{
		"$collStats", "$currentOp", "$indexStats", "$listSearchIndexes", "$sample", "$shardedDataDistribution", "$mergeCursors",
	} {
		t.Run("pipeline/"+stage, func(t *testing.T) {
			command := mongoDBPlanTestDocument(t, fmt.Sprintf(
				`{"aggregate":"orders","pipeline":[{"$match":{"x":1}},{%q:{}}]}`,
				stage,
			))
			assert.False(t, mongoDBExplainable("shop", "command", command))
		})
	}
}

func TestMongoDBExplainKeepsOriginalQuery(t *testing.T) {
	for _, commandType := range []string{"find", "aggregate"} {
		t.Run(commandType, func(t *testing.T) {
			command := mongoDBPlanTestDocument(t, fmt.Sprintf(`{
				%q: "orders",
				"filter": {"customer": "original-value"},
				"let": {"NOW": 1, "CLUSTER_TIME": 2, "threshold": 42},
				"$db": "shop",
				"readConcern": {"level": "majority"},
				"writeConcern": {"w": 1},
				"needsMerge": true,
				"fromMongos": true,
				"mayBypassWriteBlocking": true,
				"$readPreference": {"mode": "secondaryPreferred"},
				"$clusterTime": {"clusterTime": 1},
				"lsid": {"id": "sample-session"},
				"comment": "sample-comment",
				"maxTimeMS": 999999,
				"txnNumber": 1,
				"autocommit": false,
				"startTransaction": true
			}`, commandType))
			before, err := bson.Marshal(command)
			require.NoError(t, err)
			explain := mongoDBExplainCommand(command, time.Second)
			inner := explain[0].Value.(bson.D)
			assert.Equal(t, command[0], inner[0])
			filter, ok := queryStatsDocumentValue(inner, "filter")
			require.True(t, ok)
			assert.Equal(t, command[1].Value, filter)
			for _, key := range []string{"$db", "readConcern", "writeConcern", "needsMerge", "fromMongos", "mayBypassWriteBlocking"} {
				_, present := queryStatsDocumentValue(inner, key)
				assert.False(t, present, key)
			}
			variables, present := queryStatsDocumentValue(inner, "let")
			require.True(t, present)
			assert.Equal(t, mongoDBPlanTestDocument(t, `{"threshold":42}`), variables)
			for _, key := range []string{
				"$readPreference", "$clusterTime", "lsid", "comment", "maxTimeMS", "txnNumber", "autocommit", "startTransaction",
			} {
				value, present := queryStatsDocumentValue(inner, key)
				require.True(t, present, key)
				original, _ := queryStatsDocumentValue(command, key)
				assert.Equal(t, original, value, key)
			}
			_, cursor := queryStatsDocumentValue(inner, "cursor")
			assert.Equal(t, commandType == "aggregate", cursor)
			verbosity, ok := queryStatsDocumentValue(explain, "verbosity")
			require.True(t, ok)
			assert.Equal(t, "queryPlanner", verbosity)
			maxTime, ok := queryStatsDocumentValue(explain, "maxTimeMS")
			require.True(t, ok)
			assert.EqualValues(t, 1000, maxTime)
			after, err := bson.Marshal(command)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func TestMongoDBExplainLet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		want    string
	}{
		{
			name: "find with user variable",
			command: `{
				"find": "orders",
				"filter": {"$expr": {"$gt": ["$amount", "$$threshold"]}},
				"let": {"threshold": 42}
			}`,
			want: `{
				"find": "orders",
				"filter": {"$expr": {"$gt": ["$amount", "$$threshold"]}},
				"let": {"threshold": 42}
			}`,
		},
		{
			name: "aggregate with mixed variables",
			command: `{
				"aggregate": "orders",
				"pipeline": [{"$match": {"$expr": {"$gt": ["$amount", "$$threshold"]}}}],
				"let": {"NOW": 1, "threshold": {"$add": [40, 2]}, "CLUSTER_TIME": 2}
			}`,
			want: `{
				"aggregate": "orders",
				"pipeline": [{"$match": {"$expr": {"$gt": ["$amount", "$$threshold"]}}}],
				"let": {"threshold": {"$add": [40, 2]}},
				"cursor": {}
			}`,
		},
		{
			name:    "system variables only",
			command: `{"find":"orders","let":{"NOW":1,"CLUSTER_TIME":2}}`,
			want:    `{"find":"orders"}`,
		},
		{
			name:    "empty variables",
			command: `{"find":"orders","let":{}}`,
			want:    `{"find":"orders"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := mongoDBPlanTestDocument(t, tc.command)
			explain := mongoDBExplainCommand(command, time.Second)
			assert.Equal(t, mongoDBPlanTestDocument(t, tc.want), explain[0].Value)
			assert.Equal(t, mongoDBPlanTestDocument(t, tc.command), command)
		})
	}
}

func TestMongoDBExplainCursor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		want    string
	}{
		{
			"count",
			`{"count":"orders","$db":"shop"}`,
			`{"count":"orders"}`,
		},
		{
			"distinct",
			`{"distinct":"orders","key":"customer","$db":"shop"}`,
			`{"distinct":"orders","key":"customer"}`,
		},
		{
			"aggregate after metadata",
			`{"$db":"shop","aggregate":"orders","pipeline":[]}`,
			`{"aggregate":"orders","pipeline":[],"cursor":{}}`,
		},
		{
			"existing cursor",
			`{"aggregate":"orders","pipeline":[],"cursor":{"batchSize":10},"$db":"shop"}`,
			`{"aggregate":"orders","pipeline":[],"cursor":{"batchSize":10}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := mongoDBPlanTestDocument(t, tc.command)
			explain := mongoDBExplainCommand(command, time.Second)
			assert.Equal(t, mongoDBPlanTestDocument(t, tc.want), explain[0].Value)
			assert.Equal(t, mongoDBPlanTestDocument(t, tc.command), command)
		})
	}
}

func TestMongoDBPlanClusteredBoundsObfuscation(t *testing.T) {
	var firstSignature string
	for _, tc := range []struct {
		name  string
		value interface{}
	}{
		{
			"string",
			"private-record-id",
		},
		{
			"objectID",
			primitive.NewObjectID(),
		},
		{
			"date",
			primitive.NewDateTimeFromTime(time.Unix(1700000000, 0)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage := bson.D{
				{
					Key:   "stage",
					Value: "CLUSTERED_IXSCAN",
				},
				{
					Key:   "nReturned",
					Value: 7,
				},
				{
					Key:   "minRecord",
					Value: tc.value,
				},
				{
					Key:   "maxRecord",
					Value: tc.value,
				},
			}
			planner := bson.D{
				{
					Key:   "winningPlan",
					Value: stage,
				},
			}
			plan := bson.D{
				{
					Key:   "queryPlanner",
					Value: planner,
				},
				{
					Key: "executionStats",
					Value: bson.D{
						{
							Key:   "executionStages",
							Value: stage,
						},
					},
				},
				{
					Key: "stages",
					Value: bson.A{
						bson.D{
							{
								Key: "$cursor",
								Value: bson.D{
									{
										Key:   "queryPlanner",
										Value: planner,
									},
								},
							},
						},
					},
				},
				{
					Key: "shards",
					Value: bson.D{
						{
							Key: "shard1",
							Value: bson.D{
								{
									Key:   "queryPlanner",
									Value: planner,
								},
							},
						},
					},
				},
			}
			before, err := bson.Marshal(plan)
			require.NoError(t, err)
			definition, signature, err := formatMongoDBPlan(plan)
			require.NoError(t, err)
			assert.Equal(t, 4, strings.Count(definition, `"minRecord":"?"`))
			assert.Equal(t, 4, strings.Count(definition, `"maxRecord":"?"`))
			assert.Equal(t, 4, strings.Count(definition, `"stage":"CLUSTERED_IXSCAN"`))
			assert.Equal(t, 4, strings.Count(definition, `"nReturned":7`))
			if firstSignature == "" {
				firstSignature = signature
			}
			assert.Equal(
				t,
				firstSignature,
				signature,
				"record bounds must not affect the plan signature",
			)
			after, err := bson.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func TestMongoDBPlanObfuscation(t *testing.T) {
	plan := mongoDBPlanTestDocument(t, `{
		"queryPlanner":{"namespace":"shop.orders","parsedQuery":{"customer":{"$eq":"secret-predicate"}},
			"winningPlan":{"stage":"FETCH","filter":{"active":true},"inputStage":{"stage":"IXSCAN","indexName":"customer_1",
				"keyPattern":{"customer":1,"ok":1,"command":-1,"serverInfo":1,"filter":1,"slotBasedPlan":1},
				"multiKeyPaths":{"ok":[],"command":["command"],"serverInfo":[]},"sortPattern":{"ok":1,"command":-1},
				"indexBounds":{"customer":["[secret-bounds, secret-bounds]"]}}},
			"transformBy":{"email":{"$const":"secret-transform"}},
			"slotBasedPlan":{"stages":"scan secret-sbe"}},
		"executionStats":{"nReturned":7,"totalDocsExamined":12,"executionStages":{"stage":"project",
			"projections":{"7":"secret-projection"},"inputStage":{"stage":"group",
				"expressions":{"8":"secret-expression"},"mergingExprs":["secret-merge"],"initExprs":{"8":"secret-init"}}}},
		"command":{"find":"orders","filter":{"x":"secret-command"}},
		"stages":[{"$cursor":{"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"x":"secret-cursor"}}}}},
			{"$geoNearCursor":{"queryPlanner":{"winningPlan":{"stage":"GEO_NEAR_2DSPHERE","filter":{"x":"secret-geo"}}},
				"executionStats":{"nReturned":42}}},
			{"$lookup":{"from":"orders","let":{"x":"secret-let"},"pipeline":[{"$match":{"email":"secret-lookup"}}]}},
			{"$project":{"constant":{"$literal":"secret-projection"}}}],
		"shards":{"shard1":{"queryPlanner":{"winningPlan":{"stage":"IXSCAN","filter":{"x":"secret-shard"}}},
			"command":{"find":"orders","filter":{"x":"secret-nested-command"}}}},
		"serverInfo":{"host":"private-host"},"ok":1
	}`)
	before, err := bson.Marshal(plan)
	require.NoError(t, err)
	definition, signature, err := formatMongoDBPlan(plan)
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(definition)))
	assert.NotContains(t, definition, "secret-")
	assert.NotContains(t, definition, "private-host")
	assert.NotContains(t, definition, `"slotBasedPlan":{"stages"`)
	assert.NotContains(t, definition, `"command":{"find":"orders"`)
	assert.Contains(t, definition, `"command":{"find":"?","filter":{"x":"?"}}`)
	assert.Contains(
		t,
		definition,
		`"keyPattern":{"customer":1,"ok":1,"command":-1,"serverInfo":1,"filter":1,"slotBasedPlan":1}`,
	)
	assert.Contains(t, definition, `"multiKeyPaths":{"ok":[],"command":["command"],"serverInfo":[]}`)
	assert.Contains(t, definition, `"sortPattern":{"ok":1,"command":-1}`)
	assert.Contains(t, definition, `"stage":"IXSCAN"`)
	assert.Contains(t, definition, `"indexName":"customer_1"`)
	assert.Contains(t, definition, `"customer":1`)
	assert.Contains(t, definition, `"nReturned":7`)
	assert.Contains(t, definition, `"totalDocsExamined":12`)
	assert.Contains(t, definition, `"transformBy":{"email":{"$const":"?"}}`)
	assert.Contains(t, definition, `"stage":"GEO_NEAR_2DSPHERE"`)
	assert.Contains(t, definition, `"nReturned":42`)
	assert.Len(t, signature, 16)
	after, err := bson.Marshal(plan)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	// BSON literals must not leak through a JSON-only string/number sanitizer.
	for _, literal := range []interface{}{
		primitive.NewObjectID(),
		primitive.NewDateTimeFromTime(time.Now()),
		primitive.Regex{
			Pattern: "private-regex",
			Options: "i",
		},
		primitive.Binary{Data: []byte("private-bytes")},
		nil,
	} {
		result := obfuscateMongoDBPlanLiterals(bson.D{
			{
				Key:   "value",
				Value: literal,
			},
		}).(bson.D)
		assert.Equal(t, "?", result[0].Value)
	}
}

func TestMongoDBTextPlanObfuscation(t *testing.T) {
	stage := `{
		"stage": "TEXT_MATCH",
		"indexName": "tenant_1_content_text",
		"indexPrefix": {"tenant": "secret-tenant"},
		"parsedTextQuery": {
			"terms": ["secret-term"],
			"phrases": ["secret-phrase"],
			"negatedTerms": ["secret-negated-term"],
			"negatedPhrases": ["secret-negated-phrase"]
		},
		"textIndexVersion": 3,
		"nReturned": 7
	}`
	for _, tc := range []struct {
		name string
		plan string
	}{
		{
			name: "explain",
			plan: `{"queryPlanner":{"winningPlan":%s}}`,
		},
		{
			name: "profiler",
			plan: `{"executionStats":%s}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := mongoDBPlanTestDocument(t, fmt.Sprintf(tc.plan, stage))
			before, err := bson.Marshal(plan)
			require.NoError(t, err)
			definition, signature, err := formatMongoDBPlan(plan)
			require.NoError(t, err)
			assert.NotContains(t, definition, "secret-")
			for _, expected := range []string{
				`"indexPrefix":{"tenant":"?"}`,
				`"terms":["?"]`,
				`"phrases":["?"]`,
				`"negatedTerms":["?"]`,
				`"negatedPhrases":["?"]`,
				`"stage":"TEXT_MATCH"`,
				`"indexName":"tenant_1_content_text"`,
				`"textIndexVersion":3`,
				`"nReturned":7`,
			} {
				assert.Contains(t, definition, expected)
			}
			after, err := bson.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after)

			changedStage := strings.ReplaceAll(stage, "secret-", "changed-")
			changedPlan := mongoDBPlanTestDocument(t, fmt.Sprintf(tc.plan, changedStage))
			_, changedSignature, err := formatMongoDBPlan(changedPlan)
			require.NoError(t, err)
			assert.Equal(t, signature, changedSignature, "text query literals must not affect the plan signature")
		})
	}
}

func TestMongoDBPlanExpressionObfuscation(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan string
		want string
	}{
		{
			name: "timeseries predicates with plan attribute names",
			plan: `{"queryPlanner":{"winningPlan":{"queryPlan":{
				"stage":"UNPACK_TS_BUCKET",
				"eventFilter":{"keyPattern":{"$eq":"secret-event"},"indexKeyPattern":{"$eq":"secret-index"}},
				"wholeBucketFilter":{"sortPattern":{"$eq":"secret-bucket"},"multiKeyPaths":{"$eq":"secret-path"}}
			}}}}`,
			want: `{"queryPlanner":{"winningPlan":{"queryPlan":{
				"stage":"UNPACK_TS_BUCKET",
				"eventFilter":{"keyPattern":{"$eq":"?"},"indexKeyPattern":{"$eq":"?"}},
				"wholeBucketFilter":{"sortPattern":{"$eq":"?"},"multiKeyPaths":{"$eq":"?"}}
			}}}}`,
		},
		{
			name: "timeseries modify predicates",
			plan: `{"queryPlanner":{"winningPlan":{
				"stage":"TIMESERIES_MODIFY",
				"bucketFilter":{"keyPattern":{"$eq":"secret-bucket"}},
				"residualFilter":{"sortPattern":{"$eq":"secret-residual"}}
			}}}`,
			want: `{"queryPlanner":{"winningPlan":{
				"stage":"TIMESERIES_MODIFY",
				"bucketFilter":{"keyPattern":{"$eq":"?"}},
				"residualFilter":{"sortPattern":{"$eq":"?"}}
			}}}`,
		},
		{
			name: "column scan predicates",
			plan: `{"queryPlanner":{"winningPlan":{"queryPlan":{
				"stage":"COLUMN_SCAN",
				"filtersByPath":{"indexKeyPattern":{"$eq":"secret-path"}},
				"residualPredicate":{"multiKeyPaths":{"$eq":"secret-residual"}}
			}}}}`,
			want: `{"queryPlanner":{"winningPlan":{"queryPlan":{
				"stage":"COLUMN_SCAN",
				"filtersByPath":{"indexKeyPattern":{"$eq":"?"}},
				"residualPredicate":{"multiKeyPaths":{"$eq":"?"}}
			}}}}`,
		},
		{
			name: "search query",
			plan: `{"queryPlanner":{"winningPlan":{
				"queryPlan":{"stage":"SEARCH","isSearchMeta":false,
					"searchQuery":{"text":{"query":["secret-term","secret-phrase"],"path":"content","fuzzy":{"maxEdits":2}}}},
				"slotBasedPlan":{"stages":"secret-sbe"},
				"remotePlans":[{
					"mongotQuery":{"text":{"query":"secret-remote-query","path":"content"}},
					"explain":{"query":{"type":"TermQuery","args":{"path":"content","value":"secret-remote-term"}}}
				}]
			}}}`,
			want: `{"queryPlanner":{"winningPlan":{
				"queryPlan":{"stage":"SEARCH","isSearchMeta":false,
					"searchQuery":{"text":{"query":["?","?"],"path":"?","fuzzy":{"maxEdits":"?"}}}}
			}}}`,
		},
		{
			name: "query parameters",
			plan: `{"queryPlanner":{"winningPlan":{
				"queryPlan":{"nodeType":"Root"},
				"queryParameters":{"0":"secret-parameter","1":42,"2":true,"3":{"values":["secret-nested",null]}},
				"slotBasedPlan":{"stages":"secret-sbe"}
			}}}`,
			want: `{"queryPlanner":{"winningPlan":{
				"queryPlan":{"nodeType":"Root"},
				"queryParameters":{"0":"?","1":"?","2":"?","3":{"values":["?","?"]}}
			}}}`,
		},
		{
			name: "block aggregation expressions",
			plan: `{"executionStats":{"stage":"block_group","nReturned":7,
				"blockExpressions":{"7":"valueBlockAggSum(s6, 123456789)"},
				"rowExpressions":{"8":"aggMin(\"secret-literal\")"}
			}}`,
			want: `{"executionStats":{"stage":"block_group","nReturned":7,
				"blockExpressions":{"7":"?"},"rowExpressions":{"8":"?"}
			}}`,
		},
		{
			name: "loop join predicate",
			plan: `{"executionStats":{"stage":"nlj","nReturned":7,
				"predicate":"(s7 == \"secret-literal\")"
			}}`,
			want: `{"executionStats":{"stage":"nlj","nReturned":7,"predicate":"?"}}`,
		},
		{
			name: "nested traverse expressions",
			plan: `{"executionStats":{"stage":"project","nReturned":7,"inputStage":{
				"stage":"traverse","fold":"(s7 == \"secret-fold\")","final":"(s8 == \"secret-final\")"
			}}}`,
			want: `{"executionStats":{"stage":"project","nReturned":7,"inputStage":{
				"stage":"traverse","fold":"?","final":"?"
			}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := mongoDBPlanTestDocument(t, tc.plan)
			before, err := bson.Marshal(plan)
			require.NoError(t, err)

			definition, signature, err := formatMongoDBPlan(plan)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, definition)
			assert.NotContains(t, definition, "secret-")

			after, err := bson.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after, "obfuscation must not change the original plan")

			changed := strings.NewReplacer("secret-", "changed-", "123456789", "987654321").Replace(tc.plan)
			_, changedSignature, err := formatMongoDBPlan(mongoDBPlanTestDocument(t, changed))
			require.NoError(t, err)
			assert.Equal(t, signature, changedSignature, "query literals must not affect the plan signature")
		})
	}
}

func TestMongoDBLookupPlanIndexKeyPattern(t *testing.T) {
	for _, stage := range []string{"EQ_LOOKUP", "EQ_LOOKUP_UNWIND"} {
		t.Run(stage, func(t *testing.T) {
			original := fmt.Sprintf(`{"queryPlanner":{"winningPlan":{"queryPlan":{
				"stage":%q,"foreignCollection":"shop.customers",
				"localField":"customer","foreignField":"filter","asField":"matched",
				"strategy":"IndexedLoopJoin","indexName":"lookup_idx",
				"indexKeyPattern":{"filter":1,"projection":-1,"command":1,"slotBasedPlan":-1,"remotePlans":1},
				"inputStage":{"stage":"COLLSCAN","direction":"forward"}
			}}}}`, stage)
			plan := mongoDBPlanTestDocument(t, original)
			before, err := bson.Marshal(plan)
			require.NoError(t, err)

			definition, signature, err := formatMongoDBPlan(plan)
			require.NoError(t, err)
			assert.JSONEq(t, original, definition, "index field names and directions must be preserved")

			after, err := bson.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after, "obfuscation must not change the original plan")

			changed := strings.Replace(original, `"filter":1`, `"filter":-1`, 1)
			_, changedSignature, err := formatMongoDBPlan(mongoDBPlanTestDocument(t, changed))
			require.NoError(t, err)
			assert.NotEqual(t, signature, changedSignature, "index direction must affect the plan signature")
		})
	}
}

func TestMongoDBPlanSignatureIgnoresOptimizationTime(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan string
	}{
		{
			name: "find",
			plan: `{"queryPlanner":%s}`,
		},
		{
			name: "aggregate",
			plan: `{"stages":[{"$cursor":{"queryPlanner":%s}}]}`,
		},
		{
			name: "geoNear",
			plan: `{"stages":[{"$geoNearCursor":{"queryPlanner":%s}}]}`,
		},
		{
			name: "sharded aggregate",
			plan: `{"shards":{"shard0":{"stages":[{"$cursor":{"queryPlanner":%s}}]}}}`,
		},
		{
			name: "sharded find",
			plan: `{"queryPlanner":{"winningPlan":{"stage":"SHARD_MERGE","shards":[%s]}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := fmt.Sprintf(
				tc.plan,
				`{"optimizationTimeMillis":0,"winningPlan":{"stage":"IXSCAN","indexName":"customer_1"}}`,
			)
			plan := mongoDBPlanTestDocument(t, original)
			before, err := bson.Marshal(plan)
			require.NoError(t, err)
			definition, signature, err := formatMongoDBPlan(plan)
			require.NoError(t, err)
			assert.JSONEq(t, original, definition)
			after, err := bson.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after)

			changedTime := strings.Replace(original, `"optimizationTimeMillis":0`, `"optimizationTimeMillis":28`, 1)
			definition, changedSignature, err := formatMongoDBPlan(mongoDBPlanTestDocument(t, changedTime))
			require.NoError(t, err)
			assert.JSONEq(t, changedTime, definition)
			assert.Equal(t, signature, changedSignature, "optimization time must not change the plan signature")

			for _, changedPlan := range []string{
				strings.Replace(original, `"IXSCAN"`, `"COLLSCAN"`, 1),
				strings.Replace(original, `"customer_1"`, `"customer_1_status_1"`, 1),
			} {
				_, changedSignature, err := formatMongoDBPlan(mongoDBPlanTestDocument(t, changedPlan))
				require.NoError(t, err)
				assert.NotEqual(t, signature, changedSignature, "plan structure must affect the plan signature")
			}
		})
	}
}

func TestMongoDBPlanSignaturePreservesBusinessFields(t *testing.T) {
	for _, field := range []string{
		"keyPattern",
		"indexKeyPattern",
		"sortPattern",
		"multiKeyPaths",
		"filter",
		"parsedQuery",
		"projection",
	} {
		t.Run(field, func(t *testing.T) {
			fields := `{"winningPlan":1,"optimizationTimeMillis":1}`
			withoutField := `{"winningPlan":1}`
			if field == "multiKeyPaths" {
				fields = `{"winningPlan":[],"optimizationTimeMillis":[]}`
				withoutField = `{"winningPlan":[]}`
			}
			original := fmt.Sprintf(
				`{"queryPlanner":{"winningPlan":{"stage":"IXSCAN","%s":%s}}}`,
				field,
				fields,
			)
			_, signature, err := formatMongoDBPlan(mongoDBPlanTestDocument(t, original))
			require.NoError(t, err)
			changed := strings.Replace(original, fields, withoutField, 1)
			_, changedSignature, err := formatMongoDBPlan(mongoDBPlanTestDocument(t, changed))
			require.NoError(t, err)
			assert.NotEqual(t, signature, changedSignature, "business field names must affect the plan signature")
		})
	}
}

func TestMongoDBPlanSignatureAndSize(t *testing.T) {
	first := mongoDBPlanTestDocument(
		t,
		`{"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"x":1}}}}`,
	)
	second := mongoDBPlanTestDocument(
		t,
		`{"queryPlanner":{"winningPlan":{"filter":{"x":2},"stage":"COLLSCAN"}}}`,
	)
	_, sig1, err := formatMongoDBPlan(first)
	require.NoError(t, err)
	_, sig2, err := formatMongoDBPlan(second)
	require.NoError(t, err)
	assert.Equal(
		t,
		sig1,
		sig2,
		"literal values and document key order must not create duplicate plans",
	)
	_, _, err = formatMongoDBPlan(bson.D{
		{
			Key:   "ok",
			Value: 1,
		},
	})
	require.Error(t, err)
	definition, signature, err := formatMongoDBPlan(bson.D{
		{
			Key:   "large",
			Value: strings.Repeat("x", 1<<20),
		},
	})
	require.NoError(t, err)
	assert.Greater(t, len(definition), 1<<20)
	assert.True(t, json.Valid([]byte(definition)))
	assert.Len(t, signature, 16)
}

func TestMongoDBPlanSampling(t *testing.T) {
	ipt := defaultInput()
	ipt.Dbm.ExecutionPlans.Enabled = true
	ipt.Dbm.ExecutionPlans.MaxPlans = 2
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	querySample := mongoDBPlanTestQuerySample(t)
	slowQuery := querySample
	slowQuery.normalizedQueryHash = "slow-query-hash"
	slowQuery.querySignature = "slow-query-signature"
	slowQuery.source = "slow_query"
	var querySamples []mongoDBQuerySample
	querySamples = ipt.appendMongoDBQuerySample(querySamples, querySample)
	querySamples = ipt.appendMongoDBQuerySample(querySamples, querySample)
	querySamples = ipt.appendMongoDBQuerySample(querySamples, slowQuery)
	extra := querySample
	extra.normalizedQueryHash = "extra"
	extra.querySignature = "extra-query-signature"
	querySamples = ipt.appendMongoDBQuerySample(querySamples, extra)
	require.Len(
		t,
		querySamples,
		2,
		"duplicates must not consume the sampling limit",
	)
	assert.Zero(t, ipt.dbmExplainCache.Len(), "selection must not mark a query as attempted")

	plan := mongoDBPlanTestDocument(
		t,
		`{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"x":"secret"}}}}`,
	)
	svr, connection := newMongoDBPlanTestServer(t, plan, plan, plan, plan, plan)
	points, keys := ipt.collectMongoDBPlanPoints(
		context.Background(),
		svr,
		querySamples,
	)
	require.Len(t, points, 2)
	require.Len(
		t,
		connection.commands,
		2,
		"different queries from both sampling sources must execute explain",
	)
	assert.Equal(t, "shop", connection.commands[0].Lookup("$db").StringValue())
	assert.Equal(t, "activity", points[0].GetTag("plan_source"))
	assert.Equal(t, "slow_query", points[1].GetTag("plan_source"))
	assert.Equal(t, "native-query-signature", points[0].GetTag("query_signature"))
	assert.Equal(t, "query-hash", points[0].GetTag("normalized_query_hash"))
	assert.Equal(t, querySample.timestamp, points[0].Time())
	message, ok := points[1].GetS("message")
	require.True(t, ok)
	assert.JSONEq(t, `{"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"x":"?"}}}}`, message)

	// The next snapshot should explain other queries instead of using its budget on recent ones.
	querySamples = nil
	querySamples = ipt.appendMongoDBQuerySample(querySamples, querySample)
	querySamples = ipt.appendMongoDBQuerySample(querySamples, slowQuery)
	querySamples = ipt.appendMongoDBQuerySample(querySamples, extra)
	_, _ = ipt.collectMongoDBPlanPoints(
		context.Background(),
		svr,
		querySamples,
	)
	assert.Len(t, connection.commands, 3)

	// Only successfully fed plans enter the report cache. Once the attempt TTL expires,
	// an unreported plan is still eligible, whereas an already reported one is suppressed.
	ipt.dbmPlanCache.Add(keys[0], time.Now())
	ipt.dbmExplainCache.Purge()
	querySamples = nil
	querySamples = ipt.appendMongoDBQuerySample(querySamples, querySample)
	querySamples = ipt.appendMongoDBQuerySample(querySamples, slowQuery)
	points, _ = ipt.collectMongoDBPlanPoints(
		context.Background(),
		svr,
		querySamples,
	)
	require.Len(t, points, 1)
	assert.Equal(t, "slow_query", points[0].GetTag("plan_source"))
	assert.Len(t, connection.commands, 5)
	assert.Empty(t, connection.responses)
}

func TestMongoDBExplainFailureLimits(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int32
	}{
		{
			name: "timeout",
			code: 50,
		},
		{
			name: "permission",
			code: 13,
		},
		{
			name: "parse",
			code: 9,
		},
		{
			name: "success",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			core := zapcore.NewCore(
				zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
				zapcore.AddSync(&logs),
				zapcore.WarnLevel,
			)
			previous := log.Sugar()
			log.SetSugar(zap.New(core).Sugar())
			t.Cleanup(func() { log.SetSugar(previous) })

			ipt := defaultInput()
			ipt.Dbm.ExecutionPlans.Enabled = true
			require.NoError(t, ipt.initMongoDBExecutionPlans())
			querySample := mongoDBPlanTestQuerySample(t)
			response := mongoDBPlanTestDocument(t, `{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN"}}}`)
			if tc.code != 0 {
				response = bson.D{
					{
						Key:   "ok",
						Value: 0,
					},
					{
						Key:   "code",
						Value: tc.code,
					},
					{
						Key:   "errmsg",
						Value: "original query secret",
					},
				}
			}
			svr, connection := newMongoDBPlanTestServer(t, response)
			querySamples := ipt.appendMongoDBQuerySample(nil, querySample)
			points, _ := ipt.collectMongoDBPlanPoints(
				context.Background(),
				svr,
				querySamples,
			)
			require.Len(t, connection.commands, 1, "each sample must issue at most one explain")
			assert.Equal(t, "queryPlanner", connection.commands[0].Lookup("verbosity").StringValue())
			assert.Equal(t, tc.code == 0, len(points) > 0)
			if tc.code != 0 {
				assert.Contains(t, logs.String(), querySample.normalizedQueryHash)
				assert.Contains(t, logs.String(), fmt.Sprintf("code %d", tc.code))
				assert.NotContains(t, logs.String(), "original query secret")
			} else {
				assert.Empty(t, logs.String())
			}
			querySamples = ipt.appendMongoDBQuerySample(nil, querySample)
			points, _ = ipt.collectMongoDBPlanPoints(
				context.Background(),
				svr,
				querySamples,
			)
			assert.Empty(t, points, "failed queries must also be rate limited")
			assert.Len(t, connection.commands, 1, "rate limited queries must not send another explain")
			assert.Empty(t, connection.responses)
		})
	}

	ipt := defaultInput()
	ipt.Dbm.ExecutionPlans.Enabled = true
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	querySamples := ipt.appendMongoDBQuerySample(nil, mongoDBPlanTestQuerySample(t))
	svr, connection := newMongoDBPlanTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	points, _ := ipt.collectMongoDBPlanPoints(
		ctx,
		svr,
		querySamples,
	)
	assert.Empty(t, points)
	assert.Empty(t, connection.commands, "no explain may run after the collection budget expires")
	assert.Zero(t, ipt.dbmExplainCache.Len(), "unattempted queries must remain eligible after cancellation")
}

func TestMongoDBExecutionPlansConfiguration(t *testing.T) {
	ipt := defaultInput()
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	assert.False(
		t,
		ipt.mongoDBExecutionPlansEnabled(),
		"existing DBM configurations must not start issuing explains",
	)
	assert.Nil(t, ipt.dbmExplainCache)
	_, err := toml.Decode(`[dbm.execution_plans]
enabled = true
explain_timeout = "2s"
max_plans = 5
explain_cache_ttl = "10m"
plan_cache_ttl = "2h"
`, ipt)
	require.NoError(t, err)
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	assert.Equal(t, 2*time.Second, ipt.Dbm.ExecutionPlans.ExplainTimeout.Duration)
	assert.Equal(t, 5, ipt.Dbm.ExecutionPlans.MaxPlans)
	assert.Equal(t, 10*time.Minute, ipt.Dbm.ExecutionPlans.ExplainCacheTTL.Duration)
	assert.Equal(t, 2*time.Hour, ipt.Dbm.ExecutionPlans.PlanCacheTTL.Duration)
	for _, cfg := range []*executionPlansConfig{
		nil,
		{},
	} {
		ipt := defaultInput()
		ipt.Dbm.ExecutionPlans = cfg
		require.NoError(t, ipt.initMongoDBExecutionPlans())
		assert.False(t, ipt.mongoDBExecutionPlansEnabled())
		assert.Nil(t, ipt.dbmExplainCache)
		assert.Nil(t, ipt.dbmPlanCache)
		assert.Empty(t, ipt.appendMongoDBQuerySample(nil, mongoDBPlanTestQuerySample(t)))
	}
	for _, cfg := range []*executionPlansConfig{
		{
			Enabled:        true,
			ExplainTimeout: datakit.Duration{Duration: -time.Second},
		},
		{
			Enabled:  true,
			MaxPlans: -1,
		},
	} {
		ipt := defaultInput()
		ipt.Dbm.ExecutionPlans = cfg
		require.Error(t, ipt.initMongoDBExecutionPlans())
	}
}

func TestMongoDBPlanQuerySignatureDeduplication(t *testing.T) {
	for _, tc := range []struct {
		name            string
		firstSignature  string
		secondSignature string
		secondHash      string
		wantAdditional  int
	}{
		{
			name:            "different native signatures",
			firstSignature:  "shape-a",
			secondSignature: "shape-b",
			secondHash:      "query-hash",
			wantAdditional:  1,
		},
		{
			name:            "same native signature with different normalized hashes",
			firstSignature:  "shape-a",
			secondSignature: "shape-a",
			secondHash:      "other-hash",
		},
		{
			name:       "same fallback hash",
			secondHash: "query-hash",
		},
		{
			name:           "different fallback hashes",
			secondHash:     "other-hash",
			wantAdditional: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := defaultInput()
			ipt.Dbm.ExecutionPlans.Enabled = true
			require.NoError(t, ipt.initMongoDBExecutionPlans())
			first := mongoDBPlanTestQuerySample(t)
			first.source = "slow_query"
			first.querySignature = tc.firstSignature
			second := first
			second.querySignature = tc.secondSignature
			second.normalizedQueryHash = tc.secondHash

			querySamples := ipt.appendMongoDBQuerySample(nil, first)
			querySamples = ipt.appendMongoDBQuerySample(querySamples, second)
			assert.Len(t, querySamples, 1+tc.wantAdditional, "deduplicate queries within one collection")

			plan := mongoDBPlanTestDocument(t, `{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN"}}}`)
			svr, connection := newMongoDBPlanTestServer(t, plan, plan)
			points, keys := ipt.collectMongoDBPlanPoints(
				context.Background(),
				svr,
				[]mongoDBQuerySample{first},
			)
			require.Len(t, points, 1)
			require.Len(t, keys, 1)
			querySamples = ipt.appendMongoDBQuerySample(nil, second)
			assert.Len(t, querySamples, tc.wantAdditional, "explain cache must use the same query identity")

			ipt.dbmPlanCache.Add(keys[0], time.Now())
			ipt.dbmExplainCache.Purge()
			querySamples = ipt.appendMongoDBQuerySample(nil, second)
			require.Len(t, querySamples, 1)
			points, _ = ipt.collectMongoDBPlanPoints(context.Background(), svr, querySamples)
			assert.Len(t, points, tc.wantAdditional, "plan cache must use the same query identity")
			assert.Len(t, connection.commands, 2)
			assert.Empty(t, connection.responses)
		})
	}
}

func TestMongoDBPlanSourcesShareCaches(t *testing.T) {
	ipt := defaultInput()
	ipt.Dbm.ExecutionPlans.Enabled = true
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	first := mongoDBPlanTestQuerySample(t)
	second := first
	second.source = "slow_query"
	firstSamples := ipt.appendMongoDBQuerySample(nil, first)
	secondSamples := ipt.appendMongoDBQuerySample(nil, second)
	require.Len(t, firstSamples, 1)
	require.Len(t, secondSamples, 1)
	assert.Len(t, ipt.appendMongoDBQuerySample(firstSamples, second), 1, "source must not change query identity")
	plan := mongoDBPlanTestDocument(t, `{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN"}}}`)
	svr, connection := newMongoDBPlanTestServer(t, plan, plan, plan)
	points, keys := ipt.collectMongoDBPlanPoints(context.Background(), svr, firstSamples)
	require.Len(t, points, 1)
	require.Len(t, keys, 1)
	ipt.dbmPlanCache.Add(keys[0], time.Now())
	assert.Empty(t, ipt.appendMongoDBQuerySample(nil, second), "sampling limits must apply across sources")

	points, _ = ipt.collectMongoDBPlanPoints(context.Background(), svr, secondSamples)
	assert.Empty(t, points, "recheck samples selected before the other source attempted explain")
	assert.Len(t, connection.commands, 1)

	ipt.dbmExplainCache.Add(first.queryKey(), time.Now().Add(-ipt.Dbm.ExecutionPlans.ExplainCacheTTL.Duration-time.Second))
	secondSamples = ipt.appendMongoDBQuerySample(nil, second)
	require.Len(t, secondSamples, 1)
	points, _ = ipt.collectMongoDBPlanPoints(context.Background(), svr, secondSamples)
	assert.Empty(t, points, "reporting limits must apply across sources")
	assert.Len(t, connection.commands, 2)

	ipt.dbmExplainCache.Remove(first.queryKey())
	ipt.dbmPlanCache.Add(keys[0], time.Now().Add(-ipt.Dbm.ExecutionPlans.PlanCacheTTL.Duration-time.Second))
	secondSamples = ipt.appendMongoDBQuerySample(nil, second)
	points, _ = ipt.collectMongoDBPlanPoints(context.Background(), svr, secondSamples)
	require.Len(t, points, 1, "either source can report the plan again after expiration")
	assert.Equal(t, second.source, points[0].GetTag("plan_source"))
	assert.Len(t, connection.commands, 3)
	assert.Empty(t, connection.responses)
}

func TestMongoDBPlanSourcesConcurrentExplain(t *testing.T) {
	ipt := defaultInput()
	ipt.Dbm.ExecutionPlans.Enabled = true
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	querySample := mongoDBPlanTestQuerySample(t)
	plan := mongoDBPlanTestDocument(t, `{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN"}}}`)
	type result struct {
		commands int
		points   int
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, source := range []string{"activity", "slow_query"} {
		sample := querySample
		sample.source = source
		samples := ipt.appendMongoDBQuerySample(nil, sample)
		require.Len(t, samples, 1)
		svr, connection := newMongoDBPlanTestServer(t, plan)
		go func() {
			<-start
			points, _ := ipt.collectMongoDBPlanPoints(context.Background(), svr, samples)
			results <- result{commands: len(connection.commands), points: len(points)}
		}()
	}
	close(start)
	first, second := <-results, <-results
	assert.Equal(t, 1, first.commands+second.commands, "concurrent sources must only attempt explain once")
	assert.Equal(t, 1, first.points+second.points)
}

func TestMongoDBPlanObjectIdentity(t *testing.T) {
	svr := &MongodbServer{
		host:             "mongo:27017",
		databaseInstance: "test",
	}
	querySample := mongoDBPlanTestQuerySample(t)
	first := buildMongoDBPlanPoint(svr, querySample, "{}", "plan-signature")

	querySample.source = "slow_query"
	querySample.normalizedQueryHash = "different-normalized-hash"
	second := buildMongoDBPlanPoint(svr, querySample, "{}", "plan-signature")
	assert.Equal(t, first.GetTag("name"), second.GetTag("name"), "query signature identifies the same query across sampling sources")

	querySample.querySignature = "different-query-signature"
	third := buildMongoDBPlanPoint(svr, querySample, "{}", "plan-signature")
	assert.NotEqual(t, second.GetTag("name"), third.GetTag("name"), "different query signatures must not merge")

	fourth := buildMongoDBPlanPoint(svr, querySample, "{}", "different-plan-signature")
	assert.NotEqual(t, third.GetTag("name"), fourth.GetTag("name"), "different plans must not merge")
}

func TestMongoDBPlansDoNotMergeCollections(t *testing.T) {
	ipt := defaultInput()
	ipt.Dbm.ExecutionPlans.Enabled = true
	require.NoError(t, ipt.initMongoDBExecutionPlans())
	var querySamples []mongoDBQuerySample
	for _, namespace := range []struct {
		databaseName string
		collection   string
	}{
		{
			databaseName: "shop",
			collection:   "orders",
		},
		{
			databaseName: "shop",
			collection:   "users",
		},
		{
			databaseName: "shop-east",
			collection:   "orders",
		},
		{
			databaseName: "shop",
			collection:   "east-orders",
		},
	} {
		querySample := mongoDBPlanTestQuerySample(t)
		querySample.databaseName = namespace.databaseName
		querySample.collection = namespace.collection
		querySample.querySignature = ""
		querySample.operation = "command"
		querySample.command = bson.D{
			{
				Key:   "count",
				Value: namespace.collection,
			},
		}
		// The command obfuscator may erase the collection name from count/distinct,
		// producing the same normalized query hash in different collections.
		querySamples = ipt.appendMongoDBQuerySample(querySamples, querySample)
	}
	plan := mongoDBPlanTestDocument(
		t,
		`{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN"}}}`,
	)
	svr, connection := newMongoDBPlanTestServer(t, plan, plan, plan, plan)
	points, keys := ipt.collectMongoDBPlanPoints(
		context.Background(),
		svr,
		querySamples,
	)
	require.Len(t, points, 4)
	require.Len(t, keys, 4)
	assert.NotEqual(t, points[0].GetTag("name"), points[1].GetTag("name"))
	assert.NotEqual(t, points[2].GetTag("name"), points[3].GetTag("name"))
	assert.NotEqual(t, keys[2], keys[3])
	assert.Empty(t, points[0].GetTag("query_signature"), "the identity fallback must not claim a Query Metrics signature")
	assert.Empty(t, connection.responses)
}
