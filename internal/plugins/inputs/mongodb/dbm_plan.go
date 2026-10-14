// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mongodb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/cespare/xxhash/v2"
	lru "github.com/hashicorp/golang-lru/v2"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const (
	mongodbDBMPlanName   = "db_exec_plan"
	mongoDBPlanCacheSize = 5000
)

type executionPlansConfig struct {
	Enabled         bool             `toml:"enabled"`
	ExplainTimeout  datakit.Duration `toml:"explain_timeout"`
	MaxPlans        int              `toml:"max_plans"`
	ExplainCacheTTL datakit.Duration `toml:"explain_cache_ttl"`
	PlanCacheTTL    datakit.Duration `toml:"plan_cache_ttl"`
}

type mongoDBQuerySample struct {
	databaseName        string
	collection          string
	operation           string
	command             bson.D
	querySignature      string
	normalizedQueryHash string
	statement           string
	timestamp           time.Time
	source              string
}

func (querySample mongoDBQuerySample) queryKey() string {
	querySignature := querySample.querySignature
	if querySignature == "" {
		querySignature = querySample.normalizedQueryHash
	}
	return fmt.Sprintf("%s.%s-%s", querySample.databaseName, querySample.collection, querySignature)
}

func (ipt *Input) mongoDBExecutionPlansEnabled() bool {
	return ipt.Dbm != nil && ipt.Dbm.ExecutionPlans != nil && ipt.Dbm.ExecutionPlans.Enabled
}

func (ipt *Input) initMongoDBExecutionPlans() error {
	if !ipt.mongoDBExecutionPlansEnabled() {
		return nil
	}
	cfg := ipt.Dbm.ExecutionPlans
	if cfg.ExplainTimeout.Duration == 0 {
		cfg.ExplainTimeout.Duration = time.Second
	}
	if cfg.MaxPlans == 0 {
		cfg.MaxPlans = 20
	}
	if cfg.ExplainCacheTTL.Duration == 0 {
		cfg.ExplainCacheTTL.Duration = 5 * time.Minute
	}
	if cfg.PlanCacheTTL.Duration == 0 {
		cfg.PlanCacheTTL.Duration = time.Hour
	}
	if cfg.ExplainTimeout.Duration < time.Millisecond || cfg.ExplainTimeout.Duration > 30*time.Second ||
		cfg.MaxPlans < 1 || cfg.MaxPlans > 1000 ||
		cfg.ExplainCacheTTL.Duration < time.Second || cfg.PlanCacheTTL.Duration < time.Second {
		return errors.New("invalid MongoDB execution_plans limits: timeout must be 1ms..30s, max_plans 1..1000, cache TTLs at least 1s")
	}
	// Initialize the shared caches before starting the concurrent DBM collectors.
	var err error
	ipt.dbmExplainCache, err = lru.New[string, time.Time](mongoDBPlanCacheSize)
	if err != nil {
		return fmt.Errorf("create MongoDB explain cache: %w", err)
	}
	ipt.dbmPlanCache, err = lru.New[string, time.Time](mongoDBPlanCacheSize)
	if err != nil {
		return fmt.Errorf("create MongoDB plan cache: %w", err)
	}
	return nil
}

func (ipt *Input) appendMongoDBQuerySample(
	querySamples []mongoDBQuerySample,
	querySample mongoDBQuerySample,
) []mongoDBQuerySample {
	if !ipt.mongoDBExecutionPlansEnabled() || len(querySamples) >= ipt.Dbm.ExecutionPlans.MaxPlans || querySample.normalizedQueryHash == "" ||
		!mongoDBExplainable(querySample.databaseName, querySample.operation, querySample.command) {
		return querySamples
	}
	key := querySample.queryKey()
	if last, ok := ipt.dbmExplainCache.Get(key); ok && time.Since(last) < ipt.Dbm.ExecutionPlans.ExplainCacheTTL.Duration {
		return querySamples
	}
	for _, sampled := range querySamples {
		if sampled.queryKey() == key {
			return querySamples
		}
	}
	return append(querySamples, querySample)
}

func (ipt *Input) reserveMongoDBExplain(key string) bool {
	ipt.dbmExplainMu.Lock()
	defer ipt.dbmExplainMu.Unlock()

	now := time.Now()
	if last, ok := ipt.dbmExplainCache.Get(key); ok && now.Sub(last) < ipt.Dbm.ExecutionPlans.ExplainCacheTTL.Duration {
		return false
	}
	// Failed requests are rate limited too; a permission error must not cause a request storm.
	ipt.dbmExplainCache.Add(key, now)
	return true
}

func mongoDBExplainable(databaseName, operation string, command bson.D) bool {
	if len(command) == 0 {
		return false
	}
	switch databaseName {
	case "", "admin", "local", "config":
		return false
	}
	switch operation {
	case "", "none", "insert", "update", "getmore", "killcursors", "remove":
		return false
	}
	for _, element := range command {
		switch element.Key {
		case "getMore", "insert", "update", "delete", "explain", "profile", "listCollections", "listDatabases",
			"listIndexes", "dbStats", "createIndexes", "shardCollection", "serverStatus":
			return false
		}
	}

	value, _ := queryStatsDocumentValue(command, "pipeline")
	pipeline, _ := value.(bson.A)
	for _, value := range pipeline {
		stage, ok := value.(bson.D)
		if !ok || len(stage) == 0 {
			continue
		}
		switch stage[0].Key {
		case "$collStats", "$currentOp", "$indexStats", "$listSearchIndexes", "$sample", "$shardedDataDistribution", "$mergeCursors":
			return false
		}
	}
	return true
}

func mongoDBExplainCommand(command bson.D, timeout time.Duration) bson.D {
	inner := make(bson.D, 0, len(command)+1)
	for _, element := range command {
		switch element.Key {
		case "$db", "readConcern", "writeConcern", "needsMerge", "fromMongos", "mayBypassWriteBlocking":
			continue
		case "let":
			variables, ok := element.Value.(bson.D)
			if !ok {
				continue
			}
			userVariables := make(bson.D, 0, len(variables))
			for _, variable := range variables {
				// System variables are supplied by the server for the new explain command.
				if variable.Key == "NOW" || variable.Key == "CLUSTER_TIME" {
					continue
				}
				userVariables = append(userVariables, variable)
			}
			if len(userVariables) == 0 {
				continue
			}
			element.Value = userVariables
		}
		inner = append(inner, element)
	}
	if _, ok := queryStatsDocumentValue(inner, "aggregate"); ok {
		if _, ok := queryStatsDocumentValue(inner, "cursor"); !ok {
			inner = append(inner, bson.E{
				Key:   "cursor",
				Value: bson.D{},
			})
		}
	}
	return bson.D{
		{
			Key:   "explain",
			Value: inner,
		},
		{
			Key:   "verbosity",
			Value: "queryPlanner",
		},
		{
			Key:   "maxTimeMS",
			Value: max(int64(1), timeout.Milliseconds()),
		},
	}
}

func (svr *MongodbServer) explainMongoDB(ctx context.Context, database string, command bson.D, timeout time.Duration) (bson.D, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var plan bson.D
	db := svr.cli.Database(database)
	err := db.RunCommand(
		callCtx,
		mongoDBExplainCommand(command, timeout),
	).Decode(&plan)
	return plan, err
}

func (ipt *Input) collectMongoDBPlanPoints(ctx context.Context, svr *MongodbServer, querySamples []mongoDBQuerySample) ([]*point.Point, []string) {
	var points []*point.Point
	var keys []string
	for _, querySample := range querySamples {
		if ctx.Err() != nil {
			break
		}
		// Both collectors may have selected the same query before either starts explain.
		if !ipt.reserveMongoDBExplain(querySample.queryKey()) {
			continue
		}
		plan, err := svr.explainMongoDB(
			ctx,
			querySample.databaseName,
			querySample.command,
			ipt.Dbm.ExecutionPlans.ExplainTimeout.Duration,
		)
		if err != nil {
			// Error messages can include the original command and query literals.
			var commandError mongo.CommandError
			if errors.As(err, &commandError) {
				log.Warnf("MongoDB explain failed for query %s (code %d)", querySample.normalizedQueryHash, commandError.Code)
			} else {
				log.Warnf("MongoDB explain failed for query %s (%T)", querySample.normalizedQueryHash, err)
			}
			continue
		}
		definition, signature, err := formatMongoDBPlan(plan)
		if err != nil {
			log.Warnf("skip MongoDB plan for query %s: %s", querySample.normalizedQueryHash, err)
			continue
		}
		key := fmt.Sprintf("%s-%s", querySample.queryKey(), signature)
		if last, ok := ipt.dbmPlanCache.Get(key); ok && time.Since(last) < ipt.Dbm.ExecutionPlans.PlanCacheTTL.Duration {
			continue
		}
		points = append(points, buildMongoDBPlanPoint(
			svr,
			querySample,
			definition,
			signature,
		))
		keys = append(keys, key)
	}
	return points, keys
}

func (ipt *Input) collectMongoDBPlans(ctx context.Context, querySamples []mongoDBQuerySample) {
	if !ipt.mongoDBExecutionPlansEnabled() || len(querySamples) == 0 || len(ipt.mgoSvrs) == 0 {
		return
	}
	start := time.Now()
	svr := ipt.mgoSvrs[0]
	points, keys := ipt.collectMongoDBPlanPoints(
		ctx,
		svr,
		querySamples,
	)
	if len(points) == 0 {
		return
	}
	if err := ipt.feeder.Feed(point.Object, points,
		dkio.WithCollectCost(time.Since(start)),
		dkio.WithElection(ipt.Election),
		dkio.WithSource(dbmFeedName),
		dkio.WithInput(inputName),
	); err != nil {
		ipt.feeder.FeedLastError(err.Error(),
			metrics.WithLastErrorInput(inputName),
			metrics.WithLastErrorCategory(point.Object),
		)
		log.Errorf("feed MongoDB execution plans failed: %s", err)
		return
	}
	for _, key := range keys {
		ipt.dbmPlanCache.Add(key, time.Now())
	}
}

func formatMongoDBPlan(plan bson.D) (string, string, error) {
	// Remove response metadata at the top level before obfuscation.
	// Removing these names recursively would erase business fields in indexes.
	cleaned := make(bson.D, 0, len(plan))
	for _, element := range plan {
		switch element.Key {
		case "command", "serverInfo", "serverParameters", "ok", "$clusterTime", "operationTime",
			"$configServerState", "lastCommittedOpTime", "$gleStats":
			continue
		}
		cleaned = append(cleaned, element)
	}
	cleaned = obfuscateMongoDBPlan(cleaned).(bson.D)
	if len(cleaned) == 0 {
		return "", "", errors.New("empty execution plan")
	}
	data, err := bson.MarshalExtJSON(cleaned, false, false)
	if err != nil {
		return "", "", errors.New("cannot encode execution plan")
	}
	// Sort document keys for a stable signature without converting large integers to float64.
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	var canonical interface{}
	if err := decoder.Decode(&canonical); err != nil {
		return "", "", errors.New("cannot decode execution plan JSON")
	}
	// Normalize only the signature input so the reported plan retains its statistics.
	normalizeMongoDBPlan(canonical)
	normalized, err := json.Marshal(canonical)
	if err != nil {
		return "", "", errors.New("cannot normalize execution plan JSON")
	}
	return string(data), fmt.Sprintf("%016x", xxhash.Sum64(normalized)), nil
}

func normalizeMongoDBPlan(value interface{}) {
	switch v := value.(type) {
	case map[string]interface{}:
		// Planner documents, including shard plans, carry the winning plan.
		if _, ok := v["winningPlan"]; ok {
			delete(v, "optimizationTimeMillis")
		}
		for key, child := range v {
			switch key {
			case "keyPattern", "indexKeyPattern", "multiKeyPaths", "sortPattern":
				continue
			}
			if !isMongoDBPlanLiteralField(key) {
				normalizeMongoDBPlan(child)
			}
		}
	case []interface{}:
		for _, child := range v {
			normalizeMongoDBPlan(child)
		}
	}
}

// Preserve plan stages, indexes and statistics while masking predicate literals
// and nested aggregation expressions. Remove SBE's free-form plan text and remote
// search plans, which can embed constants.
func obfuscateMongoDBPlan(value interface{}) interface{} {
	switch v := value.(type) {
	case bson.D:
		result := make(bson.D, 0, len(v))
		for _, element := range v {
			switch element.Key {
			case "slotBasedPlan", "remotePlans":
				continue
			case "keyPattern", "indexKeyPattern", "multiKeyPaths", "sortPattern":
				// Keys here are business field names, not plan attributes.
			default:
				if isMongoDBPlanLiteralField(element.Key) {
					element.Value = obfuscateMongoDBPlanLiterals(element.Value)
				} else {
					element.Value = obfuscateMongoDBPlan(element.Value)
				}
			}
			result = append(result, element)
		}
		return result
	case bson.A:
		result := make(bson.A, len(v))
		for index, item := range v {
			result[index] = obfuscateMongoDBPlan(item)
		}
		return result
	default:
		return value
	}
}

func isMongoDBPlanLiteralField(key string) bool {
	switch key {
	case "filter", "parsedQuery", "parsedTextQuery", "searchQuery", "queryParameters", "indexBounds", "indexPrefix",
		"eventFilter", "wholeBucketFilter", "bucketFilter", "residualFilter", "filtersByPath", "residualPredicate",
		"bounds", "startKey", "endKey", "seekKeyLow", "seekKeyHigh", "lowKey", "highKey", "minRecord", "maxRecord",
		"transformBy", "projection", "projections", "let", "command", "expressions", "mergingExprs", "initExprs",
		"blockExpressions", "rowExpressions", "predicate", "fold", "final":
		return true
	case "$cursor", "$geoNearCursor":
		// Cursor stages contain plan attributes and statistics, not just query expressions.
		return false
	default:
		return strings.HasPrefix(key, "$")
	}
}

func obfuscateMongoDBPlanLiterals(value interface{}) interface{} {
	switch v := value.(type) {
	case bson.D:
		result := make(bson.D, len(v))
		for index, element := range v {
			result[index] = bson.E{
				Key:   element.Key,
				Value: obfuscateMongoDBPlanLiterals(element.Value),
			}
		}
		return result
	case bson.A:
		result := make(bson.A, len(v))
		for index, item := range v {
			result[index] = obfuscateMongoDBPlanLiterals(item)
		}
		return result
	default:
		return "?"
	}
}

func buildMongoDBPlanPoint(svr *MongodbServer, querySample mongoDBQuerySample, definition, signature string) *point.Point {
	var kvs point.KVs
	for key, value := range svr.getDefaultTags() {
		kvs = kvs.AddTag(key, value)
	}
	querySignature := querySample.querySignature
	if querySignature == "" {
		querySignature = generateMongoDBQuerySignature(
			querySample.databaseName,
			querySample.collection,
			querySample.normalizedQueryHash,
		)
	}
	planName := generatePlanCacheKey(querySignature, signature)
	objectName := fmt.Sprintf("%s-%s", svr.host, planName)
	if svr.databaseInstance != "" {
		objectName = fmt.Sprintf("%s-%s-%s", svr.host, svr.databaseInstance, planName)
	}
	kvs = kvs.AddTag("name", objectName)
	kvs = kvs.AddTag("database_type", "MongoDB")
	kvs = kvs.AddTag("database_name", querySample.databaseName)
	kvs = kvs.AddTag("collection", querySample.collection)
	kvs = kvs.AddTag("plan_type", "JSON")
	kvs = kvs.AddTag("plan_signature", signature)
	kvs = kvs.AddTag("normalized_query_hash", querySample.normalizedQueryHash)
	if querySample.querySignature != "" {
		kvs = kvs.AddTag("query_signature", querySample.querySignature)
	}
	kvs = kvs.AddTag("plan_source", querySample.source)
	kvs = kvs.Set("message", definition)
	kvs = kvs.Set("statement", querySample.statement)
	opts := append(point.DefaultObjectOptions(), point.WithTime(querySample.timestamp))
	return point.NewPoint(mongodbDBMPlanName, kvs, opts...)
}

func generatePlanCacheKey(querySignature, planSignature string) string {
	key := fmt.Sprintf("%s:%s", querySignature, planSignature)
	return fmt.Sprintf("%016x", xxhash.Sum64String(key))
}
