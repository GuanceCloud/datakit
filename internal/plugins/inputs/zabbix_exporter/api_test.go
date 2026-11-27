// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZabbixAPIAuth(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		modern       bool
	}{
		{name: "omitted"},
		{name: "legacy", config: "use_modern_api_auth = false"},
		{name: "modern", config: "use_modern_api_auth = true", modern: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input Input
			_, err := toml.Decode(tc.config, &input)
			require.NoError(t, err)
			require.Equal(t, tc.modern, input.UseModernAPIAuth)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "application/json-rpc", r.Header.Get("Content-Type"))
				var request struct {
					Method string                 `json:"method"`
					Params map[string]interface{} `json:"params"`
					Auth   *string                `json:"auth"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var result interface{}
				switch request.Method {
				case "user.login":
					assert.Nil(t, request.Auth)
					assert.Empty(t, r.Header.Get("Authorization"))
					userParam := "user"
					if tc.modern {
						userParam = "username"
					}
					assert.Equal(t, map[string]interface{}{userParam: "Admin", "password": "test-password"}, request.Params)
					result = "test-session-token"
				case "item.get":
					assert.Equal(t, "123", request.Params["itemids"])
					if tc.modern {
						assert.Nil(t, request.Auth)
						assert.Equal(t, "Bearer test-session-token", r.Header.Get("Authorization"))
					} else {
						if assert.NotNil(t, request.Auth) {
							assert.Equal(t, "test-session-token", *request.Auth)
						}
						assert.Empty(t, r.Header.Get("Authorization"))
					}
					result = []map[string]string{{
						"itemid": "123", "hostid": "456", "type": "5",
						"name": "Queue", "key_": "zabbix[queue]", "units": "",
					}}
				default:
					t.Errorf("unexpected method: %s", request.Method)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
					"jsonrpc": "2.0", "id": 1, "result": result,
				}))
			}))
			defer server.Close()

			api := &ZabbixAPI{server: server.URL, user: "Admin", pw: "test-password", useModernAuth: input.UseModernAPIAuth}
			api.getToken()
			require.Equal(t, "test-session-token", api.token)
			cd := &CacheData{
				api: api, Items: make(map[int64]*ItemC),
				Measurements: map[string]*Measurement{"zabbix": {Metric: "zabbix"}},
			}
			require.Equal(t, "zabbix", cd.getKeyName("Queue", 123))
			require.Equal(t, "zabbix[queue]", cd.Items[123].Key_)
			// Once cached, the same item must not require another API call.
			require.Equal(t, "zabbix", cd.getKeyName("Queue", 123))
			server.Close()
			require.Equal(t, 2, calls)
		})
	}
}

func TestZabbixAPIConcurrentTokenRefresh(t *testing.T) {
	for _, modern := range []bool{false, true} {
		name := "legacy"
		if modern {
			name = "modern"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Method string  `json:"method"`
					Auth   *string `json:"auth"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var result interface{}
				switch request.Method {
				case "user.login":
					result = "refreshed-token"
				case "item.get":
					if modern {
						assert.Nil(t, request.Auth)
						assert.Equal(t, "Bearer refreshed-token", r.Header.Get("Authorization"))
					} else if assert.NotNil(t, request.Auth) {
						assert.Equal(t, "refreshed-token", *request.Auth)
					}
					result = []map[string]string{{
						"itemid": "123", "hostid": "456", "type": "5",
						"name": "Queue", "key_": "zabbix[queue]", "units": "",
					}}
				default:
					t.Errorf("unexpected method: %s", request.Method)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
					"jsonrpc": "2.0", "id": 1, "result": result,
				}))
			}))
			defer server.Close()

			api := &ZabbixAPI{server: server.URL, useModernAuth: modern}
			api.getToken()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					api.getToken()
				}
			}()
			go func() {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					if item := api.getItemByID(123); assert.NotNil(t, item) {
						assert.Equal(t, int64(123), item.ItemID)
					}
				}
			}()
			wg.Wait()
		})
	}
}
