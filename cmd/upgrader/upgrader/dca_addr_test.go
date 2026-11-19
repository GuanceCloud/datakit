// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package upgrader

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
)

// TestDialableListenAddr: datakit's listen address may be a wildcard, which is
// not a valid connect target (on Windows the dial is refused), so the upgrader
// must fall back to loopback.
func TestDialableListenAddr(t *testing.T) {
	cases := map[string]string{
		"0.0.0.0:9529":      "127.0.0.1:9529",
		"[::]:9529":         "[::1]:9529",
		":9529":             "127.0.0.1:9529",
		"127.0.0.1:9529":    "127.0.0.1:9529",
		"localhost:9529":    "localhost:9529",
		"192.168.1.10:9529": "192.168.1.10:9529",
		"9529":              "9529", // not a host:port pair, kept untouched
		"":                  "",
	}

	for in, want := range cases {
		if got := dialableListenAddr(in); got != want {
			t.Errorf("dialableListenAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// DataKit explicitly uses tcp6 for IPv6 listen addresses, not a dual-stack socket.
func TestDialableListenAddrIPv6(t *testing.T) {
	listener, err := net.Listen("tcp6", "[::]:0")
	if err != nil {
		t.Skipf("IPv6 listener unavailable: %s", err)
	}
	defer listener.Close() //nolint:errcheck
	conn, err := net.DialTimeout("tcp", dialableListenAddr(listener.Addr().String()), time.Second)
	if err != nil {
		t.Fatalf("upgrader cannot dial IPv6 DataKit listener: %s", err)
	}
	defer conn.Close() //nolint:errcheck
}

func TestLocalDCARegistrationConfig(t *testing.T) {
	const server = "ws://localhost:8000/ws"
	const dest = "https://example.invalid/?token=test-workspace-3396"
	path := filepath.Join(t.TempDir(), "datakit.conf")
	info := httpapi.DCAInfo{
		DataKit: &ws.DataKit{RunTimeID: "running-agent"},
		Config:  httpapi.DCAConfigCompat{DCAConfig: &config.DCAConfig{Enable: true, WebsocketServer: server}},
	}
	active := `{"dataway_url":"` + dest + `"}`
	info.RegistrationID = info.RegistrationIDFor(active)
	client := &hostDatakitClient{}
	for _, setting := range []string{`urls = ["` + dest + `"]`, `url = "` + dest + `"`} {
		toml := "[dca]\nenable = true\n[dataway]\n" + setting
		require.NoError(t, os.WriteFile(path, []byte(toml), 0o600))
		require.JSONEq(t, active, client.localDCARegistrationConfig(path, &info))
	}

	// Saving a pending URL must not redirect the running instance's reports.
	next := `https://example.invalid/?token=test-pending-3396`
	require.NoError(t, os.WriteFile(path, []byte("[dca]\nenable = true\n[dataway]\nurls = [\""+next+"\"]"), 0o600))
	require.Empty(t, client.localDCARegistrationConfig(path, &info))
	info.DataKit.Config = active
	client.info = &info
	require.JSONEq(t, active, client.localDCARegistrationConfig(path, &info))

	reloaded := httpapi.DCAInfo{DataKit: &ws.DataKit{RunTimeID: "reloaded-agent"}, Config: info.Config}
	nextConfig := `{"dataway_url":"` + next + `"}`
	reloaded.RegistrationID = reloaded.RegistrationIDFor(nextConfig)
	require.JSONEq(t, nextConfig, client.localDCARegistrationConfig(path, &reloaded))
	reloaded.Config.DCAConfig = &config.DCAConfig{Enable: true, WebsocketServer: "ws://another.example.invalid/ws"}
	require.Empty(t, client.localDCARegistrationConfig(path, &reloaded))
}
