// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mysql

import (
	"errors"
	"net"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInitCfgConnectionErrors(t *testing.T) {
	cases := []struct {
		name, host, sock, reason string
		port                     int
	}{
		// The @ in the address triggers a real DSN parser error.
		{name: "parse", host: "invalid@network", port: 3306, reason: "default addr for network"},
		{name: "tcp", host: "127.0.0.1", port: -1},
		{name: "unix", sock: filepath.Join(t.TempDir(), "missing.sock")},
	}
	passwords := []string{"mysql-secret-123", "mysql-secret:@/?#%&=+'\"\\"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, password := range passwords {
				ipt := defaultInput()
				ipt.User, ipt.Pass = "test-user", password
				ipt.Host, ipt.Port, ipt.Sock = tc.host, tc.port, tc.sock
				ipt.Object.Enable = false

				err := ipt.initCfg()
				require.Error(t, err)
				require.Contains(t, err.Error(), ipt.Addr)
				if tc.reason != "" {
					require.Contains(t, err.Error(), tc.reason)
				} else {
					var netErr *net.OpError
					require.ErrorAs(t, err, &netErr)
				}
				require.NotNil(t, errors.Unwrap(err), "preserve the diagnostic error chain")
				dsn, dsnErr := ipt.getDsnString()
				require.NoError(t, dsnErr)
				for cause := err; cause != nil; cause = errors.Unwrap(cause) {
					require.NotContains(t, cause.Error(), password)
					require.NotContains(t, cause.Error(), dsn)
				}
			}
		})
	}
}
