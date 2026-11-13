// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package downloader

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpcli"
)

func TestUnsignedResourcesCannotReplacePrograms(t *testing.T) {
	for _, name := range []string{"datakit", "./datakit.exe", "bin/DATAKIT.EXE", "dk_upgrader", "dk_upgrader.exe.", "../escaped", `..\escaped`, "datakit.exe:stream", "externals/datakit-ebpf", "lib/libplatypus_jit.so", "conf.d/datakit.conf"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			installed := filepath.Join(dir, "datakit")
			require.NoError(t, os.WriteFile(installed, []byte("signed binary"), 0o755))
			payload := makeTarGz(t, name, 0o755, []byte("unsigned replacement")).Bytes()
			require.Error(t, ExtractResources(bytes.NewReader(payload), dir, "data"))
			content, err := os.ReadFile(installed)
			require.NoError(t, err)
			require.Equal(t, "signed binary", string(content))
		})
	}
}

func TestUnsignedResourceDirectories(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"._data", "data/version.json", "data/jolokia-jvm-agent.jar"} {
		payload := makeTarGz(t, name, 0o644, []byte("resource")).Bytes()
		require.NoError(t, ExtractResources(bytes.NewReader(payload), dir, "data"))
	}
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks requires Windows privileges")
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "resource")
	require.NoError(t, os.WriteFile(target, []byte("preserve"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "data", "linked")))
	payload := makeTarGz(t, "data/linked/resource", 0o644, []byte("replacement")).Bytes()
	require.ErrorContains(t, ExtractResources(bytes.NewReader(payload), dir, "data"), "resource directory")
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "preserve", string(content))
}

func TestVerifiedDownloadRejectsUntrustedArtifactsBeforeExtraction(t *testing.T) {
	artifacttest.Trust(t)
	identity := artifact.Identity{Kind: "datakit", Version: "2.18.0", OS: "linux", Arch: "arm64", Name: "datakit.tar.gz"}
	payload := makeTarGz(t, "datakit", 0o755, []byte("new binary")).Bytes()
	manifest, signature := artifacttest.Sign(t, payload, identity)
	for _, scenario := range []string{"valid", "missing signature", "tampered signature", "tampered manifest", "tampered package", "oversized package", "wrong version", "untrusted TLS", "wrong TLS hostname"} {
		t.Run(scenario, func(t *testing.T) {
			data, sig, body := append([]byte(nil), manifest...), append([]byte(nil), signature...), append([]byte(nil), payload...)
			want := identity
			switch scenario {
			case "tampered signature":
				sig[0] ^= 1
			case "tampered manifest":
				data[0] ^= 1
			case "tampered package":
				body[len(body)/2] ^= 1
			case "oversized package":
				body = append(body, 'x')
			case "wrong version":
				want.Version = "2.19.0"
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, artifact.SignatureSuffix):
					if scenario == "missing signature" {
						http.NotFound(w, r)
						return
					}
					_, _ = w.Write(sig)
				case strings.HasSuffix(r.URL.Path, artifact.ManifestSuffix):
					_, _ = w.Write(data)
				default:
					_, _ = w.Write(body)
				}
			}))
			defer server.Close()
			roots := x509.NewCertPool()
			if scenario != "untrusted TLS" {
				roots.AddCert(server.Certificate())
			}
			tlsConfig := &tls.Config{RootCAs: roots}
			if scenario == "wrong TLS hostname" {
				tlsConfig.ServerName = "wrong.example.invalid"
			}
			client := httpcli.Cli(&httpcli.Options{TLSClientConfig: tlsConfig})
			defer client.CloseIdleConnections()
			dir := t.TempDir()
			target := filepath.Join(dir, "datakit")
			require.NoError(t, os.WriteFile(target, []byte("old binary"), 0o600))
			file, err := FetchVerified(client, server.URL+"/datakit.tar.gz", want)
			if err == nil {
				err = Extract(file, dir)
				require.NoError(t, file.Close())
			}
			actual, readErr := os.ReadFile(target)
			require.NoError(t, readErr)
			if scenario == "valid" {
				require.NoError(t, err)
				require.Equal(t, "new binary", string(actual))
			} else {
				require.Error(t, err)
				if scenario == "wrong TLS hostname" {
					var hostnameErr x509.HostnameError
					require.ErrorAs(t, err, &hostnameErr)
				}
				require.Equal(t, "old binary", string(actual))
			}
		})
	}
}

func TestVerifiedDownloadOfflineRoundTripAndRedirect(t *testing.T) {
	artifacttest.Trust(t)
	identity := artifact.Identity{Kind: "datakit", Version: "2.18.0", OS: "linux", Arch: "arm64", Name: "datakit.tar.gz"}
	payload := makeTarGz(t, "resource", 0o644, []byte("resource")).Bytes()
	server := httptest.NewServer(artifacttest.SignedHandler(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}), func(string, []byte) artifact.Identity { return identity }))
	defer server.Close()
	destination := filepath.Join(t.TempDir(), "renamed-datakit.tar.gz")
	unrelated := filepath.Join(t.TempDir(), "unrelated")
	if runtime.GOOS != "windows" {
		require.NoError(t, os.WriteFile(unrelated, []byte("preserve this file"), 0o600))
		for _, suffix := range []string{artifact.ManifestSuffix, artifact.SignatureSuffix} {
			require.NoError(t, os.Symlink(unrelated, destination+suffix))
		}
	}
	download, err := FetchVerified(server.Client(), server.URL+"/datakit.tar.gz", identity)
	require.NoError(t, err)
	require.NoError(t, download.Save(destination))
	require.NoError(t, download.Close())
	if runtime.GOOS != "windows" {
		content, err := os.ReadFile(unrelated)
		require.NoError(t, err)
		require.Equal(t, "preserve this file", string(content), "sidecar writes must not follow existing symlinks")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(destination)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o644), info.Mode().Perm(), "installed public resources must be readable by non-root applications")
	}
	identity.Name = "" // Local rename does not change signed purpose/version/platform.
	file, err := artifact.VerifyLocal(destination, identity)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.NoError(t, os.WriteFile(destination, []byte("tampered after download"), 0o600))
	_, err = artifact.VerifyLocal(destination, identity)
	require.Error(t, err)
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirect.Close()
	_, err = FetchVerified(redirect.Client(), redirect.URL+"/datakit.tar.gz", identity)
	require.ErrorContains(t, err, "HTTPS to HTTP")
}
