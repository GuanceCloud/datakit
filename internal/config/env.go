// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	fp "github.com/GuanceCloud/cliutils/filter"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/pipeline-go/offload"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/aggr"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/dataway"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/filter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline/plval"
)

const envManualHostname = "ENV_HOSTNAME"

func (c *Config) loadConfdEnvs() {
	// k8s ENV confd
	if backend := datakit.GetEnv("ENV_CONFD_BACKEND"); backend != "" {
		authToken := datakit.GetEnv("ENV_CONFD_AUTH_TOKEN")
		authType := datakit.GetEnv("ENV_CONFD_AUTH_TYPE")
		basicAuthBool := datakit.GetEnv("ENV_CONFD_BASIC_AUTH")
		clientCaKeys := datakit.GetEnv("ENV_CONFD_CLIENT_CA_KEYS")
		clientCert := datakit.GetEnv("ENV_CONFD_CLIENT_CERT")
		clientKey := datakit.GetEnv("ENV_CONFD_CLIENT_KEY")
		clientInsecureBool := datakit.GetEnv("ENV_CONFD_CLIENT_INSECURE")
		backendNodesArry := datakit.GetEnv("ENV_CONFD_BACKEND_NODES")
		password := datakit.GetEnv("ENV_CONFD_PASSWORD")
		scheme := datakit.GetEnv("ENV_CONFD_SCHEME")
		table := datakit.GetEnv("ENV_CONFD_TABLE")
		separator := datakit.GetEnv("ENV_CONFD_SEPARATOR")
		username := datakit.GetEnv("ENV_CONFD_USERNAME")
		appID := datakit.GetEnv("ENV_CONFD_APP_ID")
		userID := datakit.GetEnv("ENV_CONFD_USER_ID")
		roleID := datakit.GetEnv("ENV_CONFD_ROLE_ID")
		secretID := datakit.GetEnv("ENV_CONFD_SECRET_ID")
		filter := datakit.GetEnv("ENV_CONFD_FILTER")
		path := datakit.GetEnv("ENV_CONFD_PATH")
		role := datakit.GetEnv("ENV_CONFD_ROLE")
		accessKey := datakit.GetEnv("ENV_CONFD_ACCESS_KEY")
		secretKey := datakit.GetEnv("ENV_CONFD_SECRET_KEY")
		circleIntervalInt := datakit.GetEnv("ENV_CONFD_CIRCLE_INTERVAL")
		confdNamespace := datakit.GetEnv("ENV_CONFD_CONFD_NAMESPACE")
		pipelineNamespace := datakit.GetEnv("ENV_CONFD_PIPELINE_NAMESPACE")
		region := datakit.GetEnv("ENV_CONFD_REGION")

		// some data types need to be converted
		var backendNodes []string
		err := json.Unmarshal([]byte(backendNodesArry), &backendNodes)
		if err != nil {
			l.Warnf("parse ENV_CONFD_BACKEND_NODES: %s, ignore", err)
			backendNodes = make([]string, 0)
		}
		basicAuth := false
		if basicAuthBool == "true" {
			basicAuth = true
		}
		clientInsecure := false
		if clientInsecureBool == "true" {
			clientInsecure = true
		}
		circleInterval := 60
		if interval, err := strconv.Atoi(circleIntervalInt); err == nil {
			circleInterval = interval
		} else {
			l.Warnf("parse ENV_CONFD_CIRCLE_INTERVAL: %s, ignore", err)
		}

		c.Confds = append(c.Confds, &ConfdCfg{
			Enable:            true,
			Backend:           backend,
			AuthToken:         authToken,
			AuthType:          authType,
			BasicAuth:         basicAuth,
			ClientCaKeys:      clientCaKeys,
			ClientCert:        clientCert,
			ClientKey:         clientKey,
			ClientInsecure:    clientInsecure,
			BackendNodes:      append(backendNodes[0:0], backendNodes...),
			Password:          password,
			Scheme:            scheme,
			Table:             table,
			Separator:         separator,
			Username:          username,
			AppID:             appID,
			UserID:            userID,
			RoleID:            roleID,
			SecretID:          secretID,
			Filter:            filter,
			Path:              path,
			Role:              role,
			AccessKey:         accessKey,
			SecretKey:         secretKey,
			CircleInterval:    circleInterval,
			ConfdNamespace:    confdNamespace,
			PipelineNamespace: pipelineNamespace,
			Region:            region,
		})
	}

	if v := datakit.GetEnv("ENV_GIT_URL"); v != "" {
		interval := datakit.GetEnv("ENV_GIT_INTERVAL")
		keyPath := datakit.GetEnv("ENV_GIT_KEY_PATH")
		keyPasswd := datakit.GetEnv("ENV_GIT_KEY_PW")
		branch := datakit.GetEnv("ENV_GIT_BRANCH")

		c.GitRepos = &GitRepost{
			PullInterval: interval,
			Repos: []*GitRepository{
				{
					Enable:                true,
					URL:                   v,
					SSHPrivateKeyPath:     keyPath,
					SSHPrivateKeyPassword: keyPasswd,
					Branch:                branch,
				},
			},
		}
	}
}

func (c *Config) loadPprofEnvs() {
	if v := datakit.GetEnv("ENV_ENABLE_DEBUG_FIELDS"); v != "" {
		b, _ := strconv.ParseBool(v)
		c.EnableDebugFields = b
	}

	if v := datakit.GetEnv("ENV_ENABLE_PPROF"); v != "" {
		c.EnablePProf = true
	}

	if v := datakit.GetEnv("ENV_PPROF_LISTEN"); v != "" {
		c.PProfListen = v
	}
}

func (c *Config) loadDCAEnvs() {
	// DCA settings
	if v := datakit.GetEnv("ENV_DCA_WEBSOCKET_SERVER"); v != "" {
		c.DCAConfig.Enable = true
		c.DCAConfig.WebsocketServer = v
	}
}

func (c *Config) loadLogEnvs() {
	// set logging
	if v := datakit.GetEnv("ENV_LOG_LEVEL"); v != "" {
		c.Logging.Level = v
	}

	if v := datakit.GetEnv("ENV_LOG"); v != "" {
		c.Logging.Log = v
	}

	if v := datakit.GetEnv("ENV_ERROR_LOG"); v != "" {
		c.Logging.ErrorLog = v
	}

	if v := datakit.GetEnv("ENV_GIN_LOG"); v != "" {
		c.Logging.GinLog = v
	}

	if v := datakit.GetEnv("ENV_DISABLE_LOG_COLOR"); v != "" {
		c.Logging.DisableColor = true
	}

	if v := datakit.GetEnv("ENV_LOG_ROTATE_BACKUP"); v != "" {
		count, err := strconv.Atoi(v)
		if err != nil || count <= 0 {
			l.Warnf("invalid value for ENV_LOG_ROTATE_BACKUP, need positive number but got [%s], use default value instead", v)
			count = logger.MaxBackups
		}
		c.Logging.RotateBackups = count
	}

	if v := datakit.GetEnv("ENV_LOG_ROTATE_SIZE_MB"); v != "" {
		size, err := strconv.Atoi(v)
		if err != nil || size <= 0 {
			l.Warnf("invalid value for ENV_LOG_ROTATE_SIZE_MB, need positive number but got [%s], use default value instead", v)
			size = logger.MaxSize
		}
		c.Logging.Rotate = size
	}
}

func (c *Config) loadPipelineEnvs() error {
	if c.Pipeline == nil {
		c.Pipeline = &plval.PipelineCfg{}
	}
	if v := datakit.GetEnv("ENV_IPDB"); v != "" {
		switch v {
		case "iploc":
			c.Pipeline.IPdbType = v
		default:
			l.Warnf("unknown IPDB type: %s, ignored", v)
		}
	}

	if v := datakit.GetEnv("ENV_REFER_TABLE_URL"); v != "" {
		c.Pipeline.ReferTableURL = v
	}

	if v := datakit.GetEnv("ENV_REFER_TABLE_PULL_INTERVAL"); v != "" {
		c.Pipeline.ReferTablePullInterval = v
	}

	if v := datakit.GetEnv("ENV_REFER_TABLE_USE_SQLITE"); v != "" {
		c.Pipeline.UseSQLite = true
	}

	if v := datakit.GetEnv("ENV_REFER_TABLE_SQLITE_MEM_MODE"); v != "" {
		c.Pipeline.SQLiteMemMode = true
	}

	if v := datakit.GetEnv("ENV_PIPELINE_OFFLOAD_RECEIVER"); v != "" {
		if c.Pipeline.Offload == nil {
			c.Pipeline.Offload = &offload.OffloadConfig{
				Receiver: v,
			}
		} else {
			c.Pipeline.Offload.Receiver = v
		}
	}

	if v := datakit.GetEnv("ENV_PIPELINE_OFFLOAD_ADDRESSES"); v != "" {
		if c.Pipeline.Offload == nil {
			c.Pipeline.Offload = &offload.OffloadConfig{
				Receiver:  offload.DKRcv,
				Addresses: strings.Split(v, ","),
			}
		} else {
			if c.Pipeline.Offload.Receiver == "" {
				c.Pipeline.Offload.Receiver = offload.DKRcv
			}
			c.Pipeline.Offload.Addresses = strings.Split(v, ",")
		}
	}

	if v := datakit.GetEnv("ENV_PIPELINE_DEFAULT_PIPELINE"); v != "" {
		var result map[string]string
		if err := json.Unmarshal([]byte(v), &result); err != nil {
			l.Errorf("unmarshal `ENV_PIPELINE_DEFAULT_PIPELINE` failed: %s",
				err.Error())
		} else {
			c.Pipeline.DefaultPipeline = result
		}
	}

	if v := datakit.GetEnv("ENV_PIPELINE_JIT_ENABLED"); v != "" {
		if c.Pipeline.JIT == nil {
			c.Pipeline.JIT = &plval.JITCfg{}
		}
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("parse ENV_PIPELINE_JIT_ENABLED: %w", err)
		} else {
			c.Pipeline.JIT.Enabled = enabled
		}
	}

	if v := datakit.GetEnv("ENV_PIPELINE_JIT_RUNTIME_PATH"); v != "" {
		if c.Pipeline.JIT == nil {
			c.Pipeline.JIT = &plval.JITCfg{}
		}
		c.Pipeline.JIT.RuntimePath = v
	}

	if v := datakit.GetEnv("ENV_PIPELINE_JIT_MAX_CACHED_PROGRAMS"); v != "" {
		if c.Pipeline.JIT == nil {
			c.Pipeline.JIT = &plval.JITCfg{}
		}
		maxPrograms, err := strconv.Atoi(v)
		if err != nil || maxPrograms <= 0 {
			return fmt.Errorf("ENV_PIPELINE_JIT_MAX_CACHED_PROGRAMS must be a positive integer")
		} else {
			c.Pipeline.JIT.MaxCachedPrograms = maxPrograms
		}
	}

	if v := datakit.GetEnv("ENV_PIPELINE_DISABLE_HTTP_REQUEST_FUNC"); v != "" {
		var err error
		c.Pipeline.DisableHTTPRequestFunc, err = strconv.ParseBool(v)
		if err != nil {
			l.Errorf("parse `ENV_PIPELINE_DISABLE_HTTP_REQUEST_FUNC` failed: %s", err)
		}
	}

	if v := datakit.GetEnv("ENV_PIPELINE_HTTP_REQUEST_HOST_WHITELIST"); v != "" {
		var r []string
		if err := json.Unmarshal([]byte(v), &r); err != nil {
			l.Errorf("parse `ENV_PIPELINE_HTTP_REQUEST_HOST_WHITELIST` failed: %s", err)
		}
		c.Pipeline.HTTPRequestHostWhitelist = r
	}

	if v := datakit.GetEnv("ENV_PIPELINE_HTTP_REQUEST_CIDR_WHITELIST"); v != "" {
		var r []string
		if err := json.Unmarshal([]byte(v), &r); err != nil {
			l.Errorf("parse `ENV_PIPELINE_HTTP_REQUEST_CIDR_WHITELIST` failed: %s", err)
		}
		c.Pipeline.HTTPRequestCIDRWhitelist = r
	}

	if v := datakit.GetEnv("ENV_PIPELINE_HTTP_REQUEST_DISABLE_INTERNAL_NET"); v != "" {
		var err error
		c.Pipeline.HTTPRequestDisableInternalNet, err = strconv.ParseBool(v)
		if err != nil {
			l.Errorf("parse `ENV_PIPELINE_HTTP_REQUEST_DISABLE_INTERNAL_NET` failed: %s", err)
		}
	}
	if c.Pipeline.JIT == nil {
		c.Pipeline.JIT = &plval.JITCfg{}
	}
	for _, setting := range []struct {
		name   string
		target *string
	}{
		{"ENV_PIPELINE_JIT_MODE", &c.Pipeline.JIT.Mode},
		{"ENV_PIPELINE_JIT_ON_INIT_ERROR", &c.Pipeline.JIT.OnInitError},
		{"ENV_PIPELINE_JIT_RUNTIME_SHA256", &c.Pipeline.JIT.RuntimeSHA256},
	} {
		if value := datakit.GetEnv(setting.name); value != "" {
			*setting.target = value
		}
	}
	return c.Pipeline.JIT.Validate()
}

func (c *Config) loadPointPoolEnvs() {
	if v := datakit.GetEnv("ENV_DISABLE_POINT_POOL"); v != "" {
		l.Warn("point pool disabled, this may cost too many memory")
		c.PointPool.Enable = false
	}

	if v := datakit.GetEnv("ENV_POINT_POOL_RESERVED_CAPACITY"); v != "" {
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			c.PointPool.ReservedCapacity = i
		} else {
			l.Warnf("invalid ENV_POINT_POOL_RESERVED_CAPACITY: %s, use default %d", v, c.PointPool.ReservedCapacity)
		}
	}
}

//nolint:funlen // Keep DataWay environment mappings in one place.
func (c *Config) loadDatawayEnvs() {
	if v := datakit.GetEnv("ENV_DATAWAY_SINKER_HEADER_VERSION"); v != "" {
		l.Info("ENV_DATAWAY_SINKER_HEADER_VERSION set to %q", v)
		c.Dataway.SinkerHeaderVersion = v
	}

	if v := datakit.GetEnv("ENV_DATAWAY_DROP_EXPIRED_PACKAGE_AT"); v != "" {
		l.Info("ENV_DATAWAY_DROP_EXPIRED_PACKAGE_AT set to %q", v)

		if du, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_DATAWAY_DROP_EXPIRED_PACKAGE_AT: %s, ignored", err.Error())
		} else {
			c.Dataway.DropExpiredPackageAt = du
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_TLS_INSECURE"); v != "" {
		l.Info("ENV_DATAWAY_TLS_INSECURE set to true")
		c.Dataway.InsecureSkipVerify = true
	}

	if v := datakit.GetEnv("ENV_DATAWAY_CONTENT_ENCODING"); v != "" {
		// NOTE: do not checking encoding here, invalid encoding will reset to line-protocol
		l.Infof("ENV_DATAWAY_CONTENT_ENCODING set to %q", v)
		c.Dataway.ContentEncoding = v
	}

	if v := datakit.GetEnv("ENV_DATAWAY_COMPRESSION"); v != "" {
		l.Infof("ENV_DATAWAY_COMPRESSION set to %q", v)
		c.Dataway.Compression = v
	}

	if v := datakit.GetEnv("ENV_DATAWAY_PAYLOAD_OBFUSCATION"); v != "" {
		l.Infof("ENV_DATAWAY_PAYLOAD_OBFUSCATION set to %q", v)
		c.Dataway.PayloadObfuscation = v
	}

	if v := datakit.GetEnv("ENV_DATAWAY_DISABLE_GZIP"); v != "" {
		// Legacy test-only switch. ENV_DATAWAY_COMPRESSION takes precedence.
		l.Info("ENV_DATAWAY_DISABLE_GZIP set")
		c.Dataway.GZip = false
	}

	if v := datakit.GetEnv("ENV_DATAWAY_MAX_RAW_BODY_SIZE"); v != "" {
		value, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			l.Warnf("invalid ENV_DATAWAY_MAX_RAW_BODY_SIZE: %s", v)
		} else {
			l.Info("ENV_DATAWAY_MAX_RAW_BODY_SIZE set to %q", v)

			if value < dataway.MinimalRawBodySize && c.ProtectMode {
				l.Info("ENV_DATAWAY_MAX_RAW_BODY_SIZE(%q) too small, not applied", v)
				c.Dataway.MaxRawBodySize = dataway.MinimalRawBodySize
			} else {
				c.Dataway.MaxRawBodySize = int(value)
			}
		}
	}

	// 多个 dataway 支持 ',' 分割
	// c.Dataway should not nil
	if v := datakit.GetEnv("ENV_DATAWAY"); v != "" {
		c.Dataway.URLs = strings.Split(v, ",")
	}

	if v := datakit.GetEnv("ENV_DATAWAY_IP_FAMILY_POLICY"); v != "" {
		c.Dataway.IPFamilyPolicy = v
	}

	if v := datakit.GetEnv("ENV_DATAWAY_IPV4_FALLBACK_DELAY"); v != "" {
		du, err := time.ParseDuration(v)
		if err != nil || du <= 0 {
			l.Warnf("invalid ENV_DATAWAY_IPV4_FALLBACK_DELAY %q, ignored", v)
		} else {
			c.Dataway.IPv4FallbackDelay = du
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_TIMEOUT"); v != "" {
		du, err := time.ParseDuration(v)
		if err != nil {
			l.Warnf("invalid ENV_DATAWAY_TIMEOUT: %s", v)
			c.Dataway.HTTPTimeout = time.Second * 30
		} else {
			c.Dataway.HTTPTimeout = du
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_EDGEFLOW_SLOT_ROUTING"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Dataway.EdgeFlowSlotRouting = b
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_ENABLE_HTTPTRACE"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Dataway.EnableHTTPTrace = b
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_HTTP_PROXY"); v != "" {
		c.Dataway.HTTPProxy = v
	}

	if v := datakit.GetEnv("ENV_DATAWAY_MAX_IDLE_CONNS_PER_HOST"); v != "" {
		value, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			if value <= 0 {
				l.Warnf("invalid ENV_DATAWAY_MAX_IDLE_CONNS_PER_HOST(%s): %s, ignored", v, err)
			} else {
				c.Dataway.MaxIdleConnsPerHost = int(value)
			}
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_MAX_IDLE_CONNS"); v != "" {
		value, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			if value <= 0 {
				l.Warnf("invalid ENV_DATAWAY_MAX_IDLE_CONNS(%q): %s, ignored", v)
			} else {
				c.Dataway.MaxIdleConns = int(value)
			}
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_IDLE_TIMEOUT"); v != "" {
		du, err := time.ParseDuration(v)
		if err == nil {
			c.Dataway.IdleTimeout = du
		} else {
			l.Warnf("invalid ENV_DATAWAY_IDLE_TIMEOUT(%q): %s, ignored", v, err)
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_MAX_RETRY_COUNT"); v != "" {
		value, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			l.Warnf("invalid ENV_DATAWAY_MAX_RETRY_COUNT: %q, must be an integer number", v)
		} else {
			if value < 1 {
				l.Warnf("invalid ENV_DATAWAY_MAX_RETRY_COUNT: %q, must be greater then 0", v)
			} else {
				if value > 10 {
					value = 10
				}
				c.Dataway.MaxRetryCount = int(value)
			}
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_RETRY_DELAY"); v != "" {
		value, err := time.ParseDuration(v)
		if err != nil {
			l.Warnf("invalid ENV_DATAWAY_RETRY_DELAY: %q, must be an valid golang duration", v)
		} else {
			if value < 0 {
				l.Warnf("invalid ENV_DATAWAY_RETRY_DELAY: %q, must not be a negative duration, ignored", v)
			} else {
				c.Dataway.RetryDelay = value
			}
		}
	}

	if v := datakit.GetEnv("ENV_DATAWAY_ENABLE_SINKER"); v != "" {
		c.Dataway.EnableSinker = true
		l.Infof("enable sinker on dataway")
	}

	if v := datakit.GetEnv("ENV_SINKER_GLOBAL_CUSTOMER_KEYS"); v != "" {
		c.Dataway.GlobalCustomerKeys = dataway.ParseGlobalCustomerKeys(v)
		l.Infof("set global custom keys to %v", c.Dataway.GlobalCustomerKeys)
	}

	if c.Dataway.NTP != nil {
		if v := datakit.GetEnv("ENV_DATAWAY_NTP_INTERVAL"); v != "" {
			if du, err := time.ParseDuration(v); err == nil {
				c.Dataway.NTP.Interval = du
			} else {
				l.Warnf("invalid ENV_DATAWAY_NTP_INTERVAL: %q: %s, ignored", v, err.Error())
			}
		}

		if v := datakit.GetEnv("ENV_DATAWAY_NTP_DIFF"); v != "" {
			if du, err := time.ParseDuration(v); err == nil {
				c.Dataway.NTP.SyncOnDiff = du
			} else {
				l.Warnf("invalid ENV_DATAWAY_NTP_DIFF: %q: %s, ignored", v, err.Error())
			}
		}

		if v := datakit.GetEnv("ENV_DATAWAY_DISABLE_NTP"); v != "" {
			var err error
			c.Dataway.NTP.Enable, err = strconv.ParseBool(v)
			if err != nil {
				l.Warnf("invalid ENV_DATAWAY_DISABLE_NTP: %q: %s, ignored", v, err.Error())
			}
		}
	}

	// WAL
	if c.Dataway.WAL != nil {
		if v := datakit.GetEnv("ENV_DATAWAY_WAL_CAPACITY"); v != "" {
			if x, err := strconv.ParseFloat(v, 64); err != nil {
				l.Warnf("invalid ENV_DATAWAY_WAL_CAPACITY, expect int or float, got %s, ignored", v)
			} else {
				c.Dataway.WAL.MaxCapacityGB = x
			}
		}

		if v := datakit.GetEnv("ENV_DATAWAY_WAL_WORKERS"); v != "" {
			if x, err := strconv.ParseInt(v, 10, 64); err != nil {
				l.Warnf("invalid ENV_DATAWAY_WAL_WORKERS, expect int, got %s, ignored", v)
			} else {
				c.Dataway.WAL.Workers = int(x)
			}
		}

		if v := datakit.GetEnv("ENV_DATAWAY_WAL_MEM_CAPACITY"); v != "" {
			if x, err := strconv.ParseInt(v, 10, 64); err != nil {
				l.Warnf("invalid ENV_DATAWAY_WAL_MEM_CAPACITY, expect int, got %s, ignored", v)
			} else {
				c.Dataway.WAL.MemCap = int(x)
			}
		}

		if v := datakit.GetEnv("ENV_DATAWAY_WAL_PATH"); v != "" {
			c.Dataway.WAL.Path = v
		}

		if v := datakit.GetEnv("ENV_DATAWAY_WAL_FAIL_CACHE_CLEAN_INTERVAL"); v != "" {
			if x, err := time.ParseDuration(v); err != nil {
				l.Warnf("invalid ENV_DATAWAY_WAL_FAIL_CACHE_CLEAN_INTERVAL, expect duration, got %s, ignored", v)
			} else {
				c.Dataway.WAL.FailCacheCleanInterval = x
			}
		}

		if v := datakit.GetEnv("ENV_DATAWAY_WAL_NO_DROP_CATEGORIES"); v != "" {
			c.Dataway.WAL.NoDropCategories = strings.Split(v, ",")
		}
	} else {
		l.Errorf("WAL not set, should not been here")
	}
}

func (c *Config) loadRemoteJobEnvs() {
	if s := datakit.GetEnv("ENV_REMOTE_JOB_ENABLE"); s == "" {
		return
	}
	if c.RemoteJob == nil {
		c.RemoteJob = &io.RemoteJob{}
	}
	c.RemoteJob.Enable = true
	if v := datakit.GetEnv("ENV_REMOTE_JOB_ENVS"); v != "" {
		strSlice := strings.Split(v, ",")
		for i, str := range strSlice {
			strSlice[i] = strings.TrimSpace(str)
		}
		c.RemoteJob.ENVs = strSlice
	}

	if v := datakit.GetEnv("ENV_REMOTE_JOB_JAVA_HOME"); v != "" {
		c.RemoteJob.JavaHome = v
	}
	if v := datakit.GetEnv("ENV_REMOTE_JOB_INTERVAL"); v != "" {
		c.RemoteJob.Interval = v
	}
}

func (c *Config) loadElectionEnvs() {
	if v := datakit.GetEnv("ENV_ELECTION_NODE_LABEL_SELECTOR"); v != "" {
		c.Election.NodeLabelSelector = v
	}

	if v := datakit.GetEnv("ENV_ELECTION_OPERATOR_URL"); v != "" {
		c.Election.OperatorURL = v
	}

	if v := datakit.GetEnv("ENV_ENABLE_ELECTION"); v == "" {
		return
	}

	c.Election.Enable = true

	if s := datakit.GetEnv("ENV_ELECTION_NODE_WHITELIST"); s != "" {
		err := json.Unmarshal([]byte(s), &c.Election.NodeWhitelist)
		if err != nil {
			c.Election.NodeWhitelist = strings.Split(s, ",")
		}
	}

	// default election namespace is `default`
	if v := datakit.GetEnv("ENV_NAMESPACE"); v != "" {
		c.Election.Namespace = v
	}

	if v := datakit.GetEnv("ENV_ENABLE_ELECTION_NAMESPACE_TAG"); v != "" {
		// add to global-env-tags
		c.Election.EnableNamespaceTag = true
		c.Election.Tags["election_namespace"] = c.Election.Namespace
	}

	for _, x := range []string{
		"ENV_GLOBAL_ELECTION_TAGS",
		"ENV_GLOBAL_ENV_TAGS", // Deprecated
	} {
		if v := datakit.GetEnv(x); v != "" {
			for k, v := range ParseGlobalTags(v) {
				c.Election.Tags[k] = v
			}
			break
		}
	}
}

func (c *Config) loadRecorderEnvs() {
	if v := datakit.GetEnv("ENV_ENABLE_RECORDER"); v == "" {
		return
	}

	c.Recorder.Enabled = true

	if v := datakit.GetEnv("ENV_RECORDER_PATH"); v != "" {
		c.Recorder.Path = v
	}

	if v := datakit.GetEnv("ENV_RECORDER_ENCODING"); v != "" {
		c.Recorder.Encoding = v
	}

	if v := datakit.GetEnv("ENV_RECORDER_DURATION"); v != "" {
		du, err := time.ParseDuration(v)
		if err == nil {
			c.Recorder.Duration = du
		}
	}

	if v := datakit.GetEnv("ENV_RECORDER_INPUTS"); v != "" {
		c.Recorder.Inputs = strings.Split(v, ",")
	}

	if v := datakit.GetEnv("ENV_RECORDER_CATEGORIES"); v != "" {
		c.Recorder.Categories = strings.Split(v, ",")
	}
}

func (c *Config) loadIOEnvs() {
	if v := datakit.GetEnv("ENV_IO_AUTO_TIMESTAMP_CORRECTION"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			l.Infof("set auto-timestamp-correction to %v", b)
			c.IO.AutoTimestampCorrection = b
		}
	}

	if v := datakit.GetEnv("ENV_IO_MAX_CACHE_COUNT"); v != "" {
		val, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			l.Warnf("invalid env key ENV_IO_MAX_CACHE_COUNT, value %s, ignored", v)
		} else {
			if val < 1000 {
				l.Warnf("reset cache count from %d to %d", val, 1000)
			} else {
				l.Infof("set cache count to %d", val)
				c.IO.MaxCacheCount = int(val)
			}
		}
	}

	if v := datakit.GetEnv("ENV_IO_FLUSH_WORKERS"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			l.Warnf("invalid env key ENV_IO_FLUSH_WORKERS, value %s, err: %s ignored", v, err)
		} else {
			l.Infof("set ENV_IO_FLUSH_WORKERS to %d", n)
			c.IO.CompactWorkers = int(n)
		}
	}

	if v := datakit.GetEnv("ENV_IO_FLUSH_INTERVAL"); v != "" {
		du, err := time.ParseDuration(v)
		if err != nil {
			l.Warnf("invalid env key ENV_IO_FLUSH_INTERVAL, value %s, err: %s ignored", v, err)
		} else {
			l.Infof("set ENV_IO_FLUSH_INTERVAL to %s", du)
			c.IO.CompactInterval = du
		}
	}

	if v := datakit.GetEnv("ENV_IO_FEED_CHAN_SIZE"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			l.Warnf("invalid env key ENV_IO_FEED_CHAN_SIZE, value %s, err: %s ignored", v, err)
		} else {
			l.Infof("set ENV_IO_FEED_CHAN_SIZE to %d", n)
			c.IO.FeedChanSize = int(n)
		}
	}

	// filters
	if v := datakit.GetEnv("ENV_IO_FILTERS"); v != "" {
		var x map[string]filter.FilterConditions

		if err := json.Unmarshal([]byte(v), &x); err != nil {
			l.Warnf("json.Unmarshal: %s, ignored", err)
		} else {
			for k, arr := range x {
				for _, c := range arr {
					arr, err := fp.GetConds(c)
					if err != nil {
						l.Warnf("parse filter condition failed %q: %q, ignored", k, c)
					}

					if len(arr) == 0 {
						l.Warnf("empty filter conditions %q", c)
					} else {
						l.Infof("filter condition ok %q", c)
					}
				}
			}

			c.IO.Filters = x
		}
	}
}

func (c *Config) loadHTTPAPIEnvs() {
	if v := datakit.GetEnv("ENV_REQUEST_RATE_LIMIT"); v != "" {
		if x, err := strconv.ParseFloat(v, 64); err != nil {
			l.Warnf("invalid ENV_REQUEST_RATE_LIMIT, expect int or float, got %s, ignored", v)
		} else {
			c.HTTPAPI.RequestRateLimit = x
		}
	}

	if v := datakit.GetEnv("ENV_REQUEST_RATE_LIMIT_TTL"); v != "" {
		if x, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_REQUEST_RATE_LIMIT_TTL: %s", err)
		} else {
			c.HTTPAPI.RequestRateLimitTTL = x
		}
	}

	if v := datakit.GetEnv("ENV_REQUEST_RATE_LIMIT_BURST"); v != "" {
		if x, err := strconv.ParseInt(v, 10, 64); err != nil {
			l.Warnf("invalid ENV_REQUEST_RATE_LIMIT_BURST: %s", err)
		} else {
			c.HTTPAPI.RequestRateLimitBurst = int(x)
		}
	}

	// HTTP server setting
	if v := datakit.GetEnv("ENV_HTTP_LISTEN"); v != "" {
		c.HTTPAPI.Listen = v
	}

	if v := datakit.GetEnv("ENV_HTTP_LISTEN_SOCKET"); v != "" {
		c.HTTPAPI.ListenSocket = v
	}

	if v := datakit.GetEnv("ENV_HTTP_IDLE_TIMEOUT"); v != "" {
		if x, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_HTTP_IDLE_TIMEOUT: %s", err)
		} else {
			c.HTTPAPI.IdleTimeout = x
		}
	}

	if v := datakit.GetEnv("ENV_HTTP_READ_TIMEOUT"); v != "" {
		if x, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_HTTP_READ_TIMEOUT: %s", err)
		} else {
			c.HTTPAPI.ReadTimeout = x
		}
	}

	if v := datakit.GetEnv("ENV_HTTP_WRITE_TIMEOUT"); v != "" {
		if x, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_HTTP_WRITE_TIMEOUT: %s", err)
		} else {
			c.HTTPAPI.WriteTimeout = x
		}
	}

	if v := datakit.GetEnv("ENV_HTTP_READ_HEADER_TIMEOUT"); v != "" {
		if x, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_HTTP_READ_HEADER_TIMEOUT: %s", err)
		} else {
			c.HTTPAPI.ReadHeaderTimeout = x
		}
	}

	if v := datakit.GetEnv("ENV_HTTP_PUBLIC_APIS"); v != "" {
		c.HTTPAPI.PublicAPIs = strings.Split(v, ",")
	}

	if v := datakit.GetEnv("ENV_HTTP_ALLOWED_CORS_ORIGINS"); v != "" {
		c.HTTPAPI.AllowedCORSOrigins = strings.Split(v, ",")
	}

	// RUM related
	if v := datakit.GetEnv("ENV_RUM_ORIGIN_IP_HEADER"); v != "" {
		c.HTTPAPI.RUMOriginIPHeader = v
	}

	if v := datakit.GetEnv("ENV_RUM_APP_ID_WHITE_LIST"); v != "" {
		c.HTTPAPI.RUMAppIDWhiteList = strings.Split(v, ",")
	}

	if v := datakit.GetEnv("ENV_ALLOWED_CORS_ORIGINS"); v != "" {
		c.HTTPAPI.AllowedCORSOrigins = strings.Split(v, ",")
	}

	if v := datakit.GetEnv("ENV_DISABLE_404PAGE"); v != "" {
		c.HTTPAPI.Disable404Page = true
	}

	if v := datakit.GetEnv("ENV_HTTP_ENABLE_TLS"); v != "" {
		if v := datakit.GetEnv("ENV_HTTP_TLS_CRT"); v != "" {
			c.HTTPAPI.TLSConf.Cert = v
		}

		if v := datakit.GetEnv("ENV_HTTP_TLS_KEY"); v != "" {
			c.HTTPAPI.TLSConf.PrivKey = v
		}
	}
}

func (c *Config) setNodenameAsHostname() {
	nodeName := localNodeNameFromEnv()
	if nodeName != "" {
		c.hostname = nodeName
		datakit.DKHost = nodeName
	}

	if v := datakit.GetEnv("ENV_K8S_CLUSTER_NODE_NAME"); v != "" {
		l.Infof("ENV_K8S_CLUSTER_NODE_NAME set to %s", v)
		c.hostname = v
		datakit.DKHost = v

		if nodeName != "" {
			if index := strings.Index(v, nodeName); index != -1 {
				nodeNamePrefix = v[:index]
				nodeNameSuffix = v[index+len(nodeName):]
			}
		}
	}
}

func (c *Config) loadAggregatorEnvs() {
	if c.Aggregator == nil {
		c.Aggregator = &aggr.Aggregator{}
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_ENDPOINTS"); v != "" {
		parts := strings.Split(v, ",")
		endpoints := make([]string, 0, len(parts))
		for _, part := range parts {
			if s := strings.TrimSpace(part); s != "" {
				endpoints = append(endpoints, s)
			}
		}
		c.Aggregator.Endpoints = endpoints
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_TIMEOUT"); v != "" {
		if du, err := time.ParseDuration(v); err != nil {
			l.Warnf("invalid ENV_AGGREGATOR_TIMEOUT: %s, ignored", err)
		} else {
			c.Aggregator.Timeout = du
		}
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_MAX_RAW_BODY_SIZE"); v != "" {
		value, err := strconv.ParseInt(v, 10, 64)
		if err != nil || value <= 0 {
			l.Warnf("invalid ENV_AGGREGATOR_MAX_RAW_BODY_SIZE: %s, ignored", v)
		} else {
			c.Aggregator.MaxRawBodySize = int(value)
		}
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_USE_LOCAL_CONFIG"); v != "" {
		if b, err := strconv.ParseBool(v); err != nil {
			l.Warnf("invalid ENV_AGGREGATOR_USE_LOCAL_CONFIG: %s, ignored", err)
		} else {
			c.Aggregator.UseLocalConfig = b
		}
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_LOCAL_CONFIG_DIR"); v != "" {
		c.Aggregator.LocalConfigDir = v
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_LOCAL_METRIC_CONFIG_FILE"); v != "" {
		c.Aggregator.LocalMetricConfigFile = v
	}

	if v := datakit.GetEnv("ENV_AGGREGATOR_LOCAL_TAIL_SAMPLING_CONFIG_FILE"); v != "" {
		c.Aggregator.LocalTailSamplingConfigFile = v
	}
}

//nolint:funlen
func (c *Config) LoadEnvs() error {
	if c.IO == nil {
		c.IO = &io.IOConf{}
	}

	// Save inputs .conf form env to disk.
	if v := datakit.GetEnv("ENV_DATAKIT_INPUTS"); v != "" {
		p := filepath.Join(datakit.ConfdDir, "ENV_DATAKIT_INPUTS.conf")
		if err := os.WriteFile(p, []byte(v), datakit.ConfPerm); err != nil {
			l.Errorf("error creating %s: %s", p, err)
			return err
		}
	}

	// first load protect mode settings, other settings depends on this flag.
	if v := datakit.GetEnv("ENV_DISABLE_PROTECT_MODE"); v != "" {
		c.ProtectMode = false
	}

	c.loadIOEnvs()
	c.loadRecorderEnvs()
	if err := c.loadPipelineEnvs(); err != nil {
		return err
	}
	c.loadHTTPAPIEnvs()
	c.loadElectionEnvs()
	c.loadAggregatorEnvs()

	for _, x := range []string{
		"ENV_GLOBAL_HOST_TAGS",
		"ENV_GLOBAL_TAGS", // Deprecated
	} {
		if v := datakit.GetEnv(x); v != "" {
			for k, v := range ParseGlobalTags(v) {
				c.GlobalHostTags[k] = v
			}
			break
		}
	}

	c.loadLogEnvs()
	c.loadDatawayEnvs()
	c.loadPointPoolEnvs()

	c.setNodenameAsHostname()
	c.loadRemoteJobEnvs()

	// Don't Add to ElectionTags.
	if v := datakit.GetEnv("ENV_CLUSTER_NAME_K8S"); v != "" {
		c.GlobalHostTags["cluster_name_k8s"] = v
	}

	// misc
	if v := datakit.GetEnv(envManualHostname); v != "" {
		c.hostname = v
		datakit.DKHost = v
	}

	c.loadDCAEnvs()
	c.loadPprofEnvs()

	for _, x := range []string{
		"ENV_DEFAULT_ENABLED_INPUTS",
		"ENV_ENABLE_INPUTS", // Deprecated
	} {
		if v := datakit.GetEnv(x); v != "" {
			if v == "-" {
				l.Warnf("no default inputs enabled!")
			} else {
				// helm 安装时，不能用直接用`,'分隔采集器名字，需转义一下这里的`,'，此处为了避免转义，支持用空格字符来分隔。
				if strings.Contains(v, " ") {
					c.DefaultEnabledInputs = strings.Split(v, " ")
				} else {
					c.DefaultEnabledInputs = strings.Split(v, ",")
				}
			}
			break
		}
	}

	if v := datakit.GetEnv("ENV_ULIMIT"); v != "" {
		u, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			l.Warnf("invalid ulimit input through ENV_ULIMIT: %v", err)
		} else {
			c.Ulimit = u
		}
	}

	if v := datakit.GetEnv("ENV_CRYPTO_AES_KEY"); v != "" {
		if c.Crypto == nil {
			c.Crypto = &configCrpto{}
		}
		c.Crypto.AESKey = v
	}

	if v := datakit.GetEnv("ENV_CRYPTO_AES_KEY_FILE"); v != "" {
		if c.Crypto == nil {
			c.Crypto = &configCrpto{}
		}
		c.Crypto.AESKeyFile = v
	}

	if v := datakit.GetEnv("ENV_MEASUREMENT_VERSION"); v != "" {
		c.MeasurementVersion = NormalizeMeasurementVersion(v)
		if c.MeasurementVersion == "" {
			l.Warnf("invalid measurement_version %q from ENV_MEASUREMENT_VERSION, ignored", v)
		}
	}

	c.loadConfdEnvs()

	return nil
}

var (
	nodeNamePrefix string
	nodeNameSuffix string
)

func RenameNode(nodeName string) string {
	return nodeNamePrefix + nodeName + nodeNameSuffix
}
