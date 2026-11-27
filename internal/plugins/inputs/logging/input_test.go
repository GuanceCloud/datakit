// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	T "testing"

	bstoml "github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail"
)

func TestEmpty(t *T.T) {
	// placeholder for the package

	t.Run(`sample-decode`, func(t *T.T) {
		ipt := defaultInput()

		_, err := bstoml.Decode(`
  logfiles = [
    # UNIX-like log path example:
    # "/var/log/*.log",  # All log files in the directory
    # "/var/log/*.txt",  # All txt files in the directory
    # "/var/log/sys*",   # All files prefixed with sys in the directory
    # "/var/log/syslog", # Unix-style file path

    # Windows log path example:
    # "C:/path/to/*.txt",
    # or like this(with space in path):
    # '''C:\\path\\to some\\*.txt''',
  ]
  ## Socket currently supports two protocols: tcp/udp. It is recommended to use internal
  ## network ports for security.
  sockets = [
	 "tcp://0.0.0.0:9540",
   "udp://0.0.0.0:9541"
  ]
		`, ipt)
		assert.NoError(t, err)

		assert.NotNil(t, ipt.LogFiles)
		assert.Len(t, ipt.LogFiles, 0)
		assert.NotNilf(t, ipt.LogFiles, "input: %+#v", ipt)
		assert.NotNilf(t, ipt.Sockets, "input: %+#v", ipt)
		assert.Len(t, ipt.Sockets, 2)
	})
}

func TestJSONAsFieldsConfig(t *T.T) {
	ipt := defaultInput()
	_, err := bstoml.Decode(`json_as_fields = true`, ipt)
	assert.NoError(t, err)
	assert.True(t, ipt.JSONAsFields)

	_, err = bstoml.Decode(`json_as_fields = "true"`, defaultInput())
	assert.Error(t, err)
}

func TestMultilineCompatibility(t *T.T) {
	t.Run("enable_multiline controls explicit and automatic patterns", func(t *T.T) {
		ipt := defaultInput()
		ipt.MultilineMatch = `^\d{4}-\d{2}-\d{2}`
		ipt.AutoMultilineExtraPatterns = make([]string, 1, 2)
		ipt.AutoMultilineExtraPatterns[0] = `^EXTRA`

		assert.False(t, ipt.enableMultiline())
		assert.Nil(t, ipt.setupMultilineOptions())

		ipt.EnableMultiline = true
		assert.Len(t, ipt.setupMultilineOptions(), 1)

		ipt.MultilineMatch = ""
		assert.Len(t, ipt.setupMultilineOptions(), 1)
		assert.Len(t, ipt.AutoMultilineExtraPatterns, 1)
	})

	t.Run("deprecated-auto-detection-enables-multiline", func(t *T.T) {
		ipt := defaultInput()
		ipt.DeprecatedAutoMultilineDetection = true
		ipt.AutoMultilineExtraPatterns = []string{`^OLD_EXTRA`}

		assert.True(t, ipt.enableMultiline())
		assert.Len(t, ipt.setupMultilineOptions(), 1)
	})
}

func TestOutputCategoriesConfig(t *T.T) {
	for _, tc := range []struct {
		value   string
		want    logtail.Outputs
		invalid bool
	}{
		{"", logtail.LoggingOnly, false},
		{`output_categories=["security_logging"]`, logtail.SecurityOnly, false},
		{`output_categories=["security_logging","logging","logging"]`, logtail.Both, false},
		{`output_categories=[]`, logtail.LoggingOnly, true},
		{`output_categories=["unknown"]`, logtail.LoggingOnly, true},
	} {
		ipt := defaultInput()
		_, err := bstoml.Decode(tc.value, ipt)
		require.NoError(t, err)
		got, err := logtail.ParseOutputs(ipt.OutputCategories)
		if tc.invalid {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}
