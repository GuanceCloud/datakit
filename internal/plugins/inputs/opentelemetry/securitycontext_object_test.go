// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecurityContextObjectIdentityUsesV2ResourceMetadata(t *testing.T) {
	body := securityContextInventory(securityContextTestObserved,
		[]any{securityContextDependency("library", "1")})
	record := securityContextLogRecord(t, securityContextSBOMSource, body)
	resourceLogs := securityContextResourceLogs(record)
	parsed, err := parseSecurityContextRecord(resourceLogs.Resource, resourceLogs.ScopeLogs[0], record,
		securityContextSBOMSource, time.Now())
	require.NoError(t, err)

	identity, err := securityContextIdentityFromRecord(parsed)
	require.NoError(t, err)
	assert.Equal(t, securityContextTestInstance, identity.objectKey)
	assert.Equal(t, map[string]string{
		securityContextObjectTagName:             securityContextTestInstance,
		securityContextObjectTagSource:           securityContextSBOMSource,
		securityContextObjectTagInstanceID:       securityContextTestInstance,
		securityContextObjectTagRuntimeID:        securityContextTestInstance,
		securityContextObjectTagService:          "checkout",
		securityContextObjectTagServiceNamespace: "shop",
		securityContextObjectTagEnv:              "prod",
		securityContextObjectTagServiceVersion:   "1.2.3",
		securityContextObjectTagTracerVersion:    "1.3.3",
		securityContextObjectTagLanguageName:     "java",
		securityContextObjectTagRuntimeName:      "OpenJDK Runtime Environment",
		securityContextObjectTagRuntimeVersion:   "21.0.4",
		securityContextObjectTagHostname:         "checkout-01",
		securityContextObjectTagArchitecture:     "amd64",
		securityContextObjectTagOS:               "linux",
	}, identity.tags)
}

func TestSecurityContextObjectIdentityRequiresInstance(t *testing.T) {
	_, err := securityContextIdentityFromRecord(&securityContextRecord{})
	require.ErrorIs(t, err, errSecurityContextInvalidIdentity)
}
