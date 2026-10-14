// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mongodb

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/event"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/address"
	"go.mongodb.org/mongo-driver/mongo/description"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/x/bsonx/bsoncore"
	"go.mongodb.org/mongo-driver/x/mongo/driver"
	"go.mongodb.org/mongo-driver/x/mongo/driver/wiremessage"
)

// Exercise the real driver's BSON encoding/decoding and the collection/feed wiring
// without requiring a MongoDB service for the unit suite.
type mongoDBPlanTestConnection struct {
	responses []bson.D
	commands  []bson.Raw
}

func newMongoDBPlanTestServer(t *testing.T, responses ...bson.D) (*MongodbServer, *mongoDBPlanTestConnection) {
	t.Helper()
	connection := &mongoDBPlanTestConnection{
		responses: responses,
	}
	opts := options.Client().SetMonitor(&event.CommandMonitor{
		Started: func(ctx context.Context, e *event.CommandStartedEvent) {
			if e.CommandName != "explain" {
				return
			}
			_, deadline := ctx.Deadline()
			assert.True(t, deadline, "explain requests must have a deadline")
			connection.commands = append(connection.commands, append(bson.Raw(nil), e.Command...))
		},
	})
	opts.Deployment = driver.SingleConnectionDeployment{C: connection}
	client, err := mongo.Connect(context.Background(), opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, client.Disconnect(context.Background()))
	})
	return &MongodbServer{
		cli:              client,
		host:             "mongo:27017",
		databaseInstance: "test",
	}, connection
}

func (*mongoDBPlanTestConnection) WriteWireMessage(context.Context, []byte) error {
	return nil
}

func (c *mongoDBPlanTestConnection) ReadWireMessage(_ context.Context, dst []byte) ([]byte, error) {
	if len(c.responses) == 0 {
		return nil, errors.New("unexpected MongoDB request")
	}
	data, err := bson.Marshal(c.responses[0])
	if err != nil {
		return nil, err
	}
	c.responses = c.responses[1:]
	index, dst := wiremessage.AppendHeaderStart(
		dst,
		wiremessage.NextRequestID(),
		0,
		wiremessage.OpMsg,
	)
	dst = wiremessage.AppendMsgFlags(dst, 0)
	dst = wiremessage.AppendMsgSectionType(dst, wiremessage.SingleDocument)
	dst = append(dst, data...)
	return bsoncore.UpdateLength(dst, index, int32(len(dst)-int(index))), nil
}

func (*mongoDBPlanTestConnection) Description() description.Server {
	return description.Server{
		CanonicalAddr:   "mongo:27017",
		Kind:            description.Standalone,
		MaxDocumentSize: 16 << 20,
		MaxMessageSize:  48 << 20,
		MaxBatchCount:   100000,
		WireVersion:     &description.VersionRange{Max: 13},
	}
}

func (*mongoDBPlanTestConnection) Close() error {
	return nil
}
func (*mongoDBPlanTestConnection) ID() string {
	return "plan-test"
}
func (*mongoDBPlanTestConnection) ServerConnectionID() *int32 {
	return nil
}
func (*mongoDBPlanTestConnection) Address() address.Address {
	return "mongo:27017"
}
func (*mongoDBPlanTestConnection) Stale() bool {
	return false
}

func TestMongoDBPlanCollectionSources(t *testing.T) {
	for _, tc := range []struct {
		name        string
		slow        bool
		statsMillis int
		disabled    bool
		failExplain bool
	}{
		{name: "activity"},
		{
			name:        "slow query with profiler stats uses explain",
			slow:        true,
			statsMillis: 2823,
		},
		{
			name: "slow explain",
			slow: true,
		},
		{
			name:        "different profiler timing uses the same explain plan",
			slow:        true,
			statsMillis: 2814,
		},
		{
			name:        "plans disabled keeps slow log",
			slow:        true,
			statsMillis: 2823,
			disabled:    true,
		},
		{
			name:     "plans disabled keeps activity",
			disabled: true,
		},
		{
			name:        "explain failure keeps activity",
			failExplain: true,
		},
		{
			name:        "explain failure keeps slow log without reusing profiler stats",
			slow:        true,
			statsMillis: 2823,
			failExplain: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			command := mongoDBPlanTestDocument(
				t,
				`{"find":"orders","filter":{"customer":"secret"},"$db":"shop"}`,
			)
			row := bson.D{
				{
					Key:   "ns",
					Value: "shop.orders",
				},
				{
					Key:   "op",
					Value: "query",
				},
				{
					Key:   "command",
					Value: command,
				},
				{
					Key:   "queryShapeHash",
					Value: "shape-hash",
				},
			}
			namespace := "admin.$cmd.aggregate"
			connection := &mongoDBPlanTestConnection{
				responses: []bson.D{
					{
						{
							Key:   "ok",
							Value: 1,
						},
					},
				},
			}
			if tc.slow {
				namespace = "shop.system.profile"
				row = append(row, bson.E{
					Key:   "ts",
					Value: primitive.NewDateTimeFromTime(time.Now()),
				})
				connection.responses = append(
					connection.responses,
					bson.D{
						{
							Key:   "ok",
							Value: 1,
						},
						{
							Key:   "was",
							Value: 1,
						},
					},
				)
			}
			if tc.statsMillis > 0 {
				row = append(row, bson.E{
					Key: "execStats",
					Value: mongoDBPlanTestDocument(t, fmt.Sprintf(
						`{"stage":"LIMIT","nReturned":101,"executionTimeMillisEstimate":%d,"limitAmount":200,
						"inputStage":{"stage":"COLLSCAN","nReturned":101,"executionTimeMillisEstimate":%d,
						"filter":{"customer":"secret"},"docsExamined":101}}`,
						tc.statsMillis,
						tc.statsMillis,
					)),
				})
			}
			connection.responses = append(connection.responses, bson.D{
				{
					Key:   "ok",
					Value: 1,
				},
				{
					Key: "cursor",
					Value: bson.D{
						{
							Key:   "id",
							Value: int64(0),
						},
						{
							Key:   "ns",
							Value: namespace,
						},
						{
							Key:   "firstBatch",
							Value: bson.A{row},
						},
					},
				},
			})
			if !tc.disabled {
				plan := mongoDBPlanTestDocument(
					t,
					`{"ok":1,"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"customer":"secret"}}}}`,
				)
				if tc.failExplain {
					plan = mongoDBPlanTestDocument(t, `{"ok":0,"code":13,"errmsg":"query contains secret"}`)
				}
				connection.responses = append(connection.responses, plan)
			}
			var explains []bson.Raw
			var profileQueries []bson.Raw
			opts := options.Client().SetMonitor(&event.CommandMonitor{
				Started: func(
					_ context.Context,
					e *event.CommandStartedEvent,
				) {
					if e.CommandName == "explain" {
						explains = append(explains, append(bson.Raw(nil), e.Command...))
					}
					if e.CommandName == "find" {
						profileQueries = append(profileQueries, append(bson.Raw(nil), e.Command...))
					}
				},
			})
			opts.Deployment = driver.SingleConnectionDeployment{C: connection}
			client, err := mongo.Connect(ctx, opts)
			require.NoError(t, err)
			t.Cleanup(func() {
				assert.NoError(t, client.Disconnect(context.Background()))
			})
			ipt := defaultInput()
			ipt.Dbm.Databases = []string{"shop"}
			ipt.Dbm.ExecutionPlans.Enabled = !tc.disabled
			ipt.mgoSvrs = []*MongodbServer{
				{
					cli:              client,
					host:             "mongo:27017",
					databaseInstance: "test",
					ipt:              ipt,
				},
			}
			feeder := dkio.NewMockedFeeder()
			ipt.feeder = feeder
			require.NoError(t, ipt.initMongoDBExecutionPlans())
			var querySamples []mongoDBQuerySample
			obfuscator := newMongoDBCommandObfuscator()
			defer obfuscator.Stop()
			var logs []*point.Point
			if tc.slow {
				ipt.slowOperationsState = newSlowOperationsState()
				ipt.slowOperationsState.cursors["shop"] = time.Now().Add(-time.Minute)
				logs, _, querySamples, err = ipt.collectMongoDBSlowOperations(ctx, obfuscator)
			} else {
				logs, _, querySamples, err = ipt.collectMongoDBActivity(ctx, obfuscator, time.Now())
			}
			require.NoError(t, err)
			require.Len(t, logs, 1)
			assert.Empty(t, explains, "collecting source data must not execute explain")
			if tc.slow {
				require.Len(t, profileQueries, 1)
				assert.EqualValues(t, 0, profileQueries[0].Lookup("projection", "execStats").Int32())
			}
			if tc.disabled {
				assert.Empty(t, querySamples)
				assert.Empty(t, explains)
				assert.Empty(t, connection.responses)
				return
			}
			require.Len(t, querySamples, 1)
			ipt.collectMongoDBPlans(ctx, querySamples)
			assert.Empty(t, connection.responses)
			require.Len(t, explains, 1)
			assert.Equal(t, "shop", explains[0].Lookup("$db").StringValue())
			assert.Equal(t, "queryPlanner", explains[0].Lookup("verbosity").StringValue())
			assert.Equal(t, "secret", explains[0].Lookup("explain", "filter", "customer").StringValue())
			assert.EqualValues(t, 1000, explains[0].Lookup("maxTimeMS").Int64())
			if tc.failExplain {
				assert.Zero(t, ipt.dbmPlanCache.Len())
				return
			}
			points, err := feeder.NPoints(1, time.Second)
			require.NoError(t, err)
			require.Len(t, points, 1)
			assert.Equal(t, mongodbDBMPlanName, points[0].Name())
			assert.Equal(
				t,
				logs[0].GetTag("normalized_query_hash"),
				points[0].GetTag("normalized_query_hash"),
			)
			assert.Equal(t, logs[0].GetTag("query_signature"), points[0].GetTag("query_signature"))
			message, ok := points[0].GetS("message")
			require.True(t, ok)
			assert.JSONEq(t, `{"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"customer":"?"}}}}`, message)
			assert.Equal(t, 1, ipt.dbmPlanCache.Len())
		})
	}
}
