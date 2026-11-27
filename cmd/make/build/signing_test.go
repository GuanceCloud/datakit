// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package build

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
)

func configureSigningTest(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	key := artifacttest.Key(t)
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	publicFile, privateFile := filepath.Join(dir, "public.pem"), filepath.Join(dir, "private.pem")
	require.NoError(t, os.WriteFile(publicFile, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}), 0o600))
	require.NoError(t, os.WriteFile(privateFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600))
	t.Setenv("DK_RELEASE_PUBLIC_KEYS_FILE", publicFile)
	t.Setenv("DK_RELEASE_SIGNING_KEY_FILE", privateFile)
}

func TestReleaseSigning(t *testing.T) {
	configureSigningTest(t)
	oldDir, oldType, oldVersion := DistDir, ReleaseType, ReleaseVersion
	t.Cleanup(func() { DistDir, ReleaseType, ReleaseVersion = oldDir, oldType, oldVersion })
	DistDir, ReleaseType, ReleaseVersion = t.TempDir(), ReleaseProduction, "2.18.0"
	require.NoError(t, os.MkdirAll(filepath.Join(DistDir, ReleaseType), 0o700))
	keys, err := artifactPublicKeys()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(DistDir, ReleaseType, "artifact-public-keys"), []byte(keys), 0o600))
	var files []ossFile
	for _, name := range []string{"datakit-linux-arm64-2.18.0.tar.gz", "datakit_lite-windows-amd64-2.18.0.tar.gz", "installer-darwin-arm64-2.18.0", "install-2.18.0.sh", "install.ps1", "version", "dk_upgrader-windows-amd64.tar.gz"} {
		filename := filepath.Join(DistDir, name)
		require.NoError(t, os.WriteFile(filename, []byte("fixture"), 0o600))
		files = append(files, ossFile{remote: name, local: filename})
	}
	signed, err := signReleaseArtifacts(files)
	require.NoError(t, err)
	require.Len(t, signed, len(files)*3)
	firstAlias := -1
	for i, file := range signed {
		mutable := file.remote == "version" || strings.HasPrefix(file.remote, "version.") || strings.HasPrefix(file.remote, "install.ps1")
		if mutable && firstAlias < 0 {
			firstAlias = i
		}
		if firstAlias >= 0 {
			require.True(t, mutable, "versioned artifacts must be uploaded before mutable entry points")
		}
	}
	verifier, err := artifact.ParsePublicKeys(keys)
	require.NoError(t, err)
	for _, file := range files {
		identity, ok := releaseArtifactIdentity(file.remote)
		require.True(t, ok)
		data, err := os.ReadFile(filepath.Join(DistDir, ReleaseType, "signatures", file.remote+artifact.ManifestSuffix))
		require.NoError(t, err)
		signature, err := os.ReadFile(filepath.Join(DistDir, ReleaseType, "signatures", file.remote+artifact.SignatureSuffix))
		require.NoError(t, err)
		_, err = verifier.Verify(data, signature, identity)
		require.NoError(t, err)
	}
	t.Setenv("DK_RELEASE_PUBLIC_KEYS_FILE", "")
	_, err = artifactPublicKeys()
	require.Error(t, err)
}

func TestReleaseSigningRejectsInvalidKeys(t *testing.T) {
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	oldDir, oldType, oldVersion := DistDir, ReleaseType, ReleaseVersion
	t.Cleanup(func() { DistDir, ReleaseType, ReleaseVersion = oldDir, oldType, oldVersion })
	for _, scenario := range []string{"missing private key", "different signing key", "changed public keys"} {
		t.Run(scenario, func(t *testing.T) {
			configureSigningTest(t)
			DistDir, ReleaseType, ReleaseVersion = t.TempDir(), ReleaseProduction, "2.18.0"
			require.NoError(t, os.MkdirAll(filepath.Join(DistDir, ReleaseType), 0o700))
			keys, err := artifactPublicKeys()
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(DistDir, ReleaseType, "artifact-public-keys"), []byte(keys), 0o600))
			filename := filepath.Join(DistDir, "datakit-linux-arm64-2.18.0.tar.gz")
			require.NoError(t, os.WriteFile(filename, []byte("fixture"), 0o600))
			var wantError string
			switch scenario {
			case "missing private key":
				t.Setenv("DK_RELEASE_SIGNING_KEY_FILE", "")
				wantError = "read signing key"
			case "different signing key":
				privatePEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(otherKey)})
				require.NoError(t, os.WriteFile(os.Getenv("DK_RELEASE_SIGNING_KEY_FILE"), privatePEM, 0o600))
				// Reject the key pair before opening or hashing any artifact.
				require.NoError(t, os.Remove(filename))
				wantError = "signing key does not match"
			case "changed public keys":
				der, err := x509.MarshalPKIXPublicKey(&otherKey.PublicKey)
				require.NoError(t, err)
				publicPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
				require.NoError(t, os.WriteFile(os.Getenv("DK_RELEASE_PUBLIC_KEYS_FILE"), publicPEM, 0o600))
				wantError = "public keys differ"
			}
			signed, err := signReleaseArtifacts([]ossFile{{local: filename, remote: filepath.Base(filename)}})
			require.ErrorContains(t, err, wantError)
			require.Nil(t, signed)
		})
	}
}

func TestBootstrapSignatureVerification(t *testing.T) {
	configureSigningTest(t)
	keys, err := artifactScriptKeys()
	require.NoError(t, err)
	for _, platform := range []string{"linux", "windows"} {
		program, extension := "bash", "sh"
		if platform == "windows" {
			program, extension = "pwsh", "ps1"
		}
		binary, err := exec.LookPath(program)
		if err != nil {
			t.Logf("%s unavailable", program)
			continue
		}
		source, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", "install.template."+extension))
		require.NoError(t, err)
		tmpl, err := template.New("install").Parse(string(source))
		require.NoError(t, err)
		var rendered bytes.Buffer
		require.NoError(t, tmpl.Execute(&rendered, struct {
			Version                     string
			ArtifactPublicKeys          []scriptPublicKey
			InstallBaseURL, BrandDomain string
		}{
			Version: "2.18.0", ArtifactPublicKeys: keys, InstallBaseURL: "example.invalid", BrandDomain: "example.invalid"}))
		start := "verify_installer() {"
		if platform == "windows" {
			start = "function Verify-InstallerArtifact("
		}
		_, function, ok := strings.Cut(rendered.String(), start)
		require.True(t, ok)
		function, _, ok = strings.Cut(function, "# End of artifact verification.")
		require.True(t, ok)
		function = start + function
		for _, scenario := range []string{"valid", "tampered package", "tampered signature", "wrong platform", "missing signature"} {
			t.Run(platform+"/"+scenario, func(t *testing.T) {
				dir := t.TempDir()
				name := "installer-" + platform + "-amd64-2.18.0"
				if platform == "windows" {
					name += ".exe"
				}
				payload := []byte("harmless installer fixture")
				identity := artifact.Identity{Kind: "installer", Version: "2.18.0", OS: platform, Arch: "amd64", Name: name}
				if scenario == "wrong platform" {
					identity.Arch = "arm64"
				}
				manifest, signature := artifacttest.Sign(t, payload, identity)
				if scenario == "tampered package" {
					payload[0] ^= 1
				}
				if scenario == "tampered signature" {
					signature[0] ^= 1
				}
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), payload, 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, name+artifact.ManifestSuffix), manifest, 0o600))
				if scenario != "missing signature" {
					require.NoError(t, os.WriteFile(filepath.Join(dir, name+artifact.SignatureSuffix), signature, 0o600))
				}
				require.NoError(t, os.Mkdir(filepath.Join(dir, "download"), 0o700))
				var command *exec.Cmd
				if platform == "linux" {
					script := `set -e
errorf() { printf '%s' "$*" >&2; }
fixture=$1
installer_file=$2
os=linux
arch=amd64
proxy=
curl() {
  local src dest
  while [ "$#" -gt 0 ]; do
    case "$1" in
      https://*) [[ "$1" == *'?token=fixture' ]] || return 1; src=${1%\?*}; src=${src##*/}; shift ;;
      -o) dest=$2; shift 2 ;;
      *) shift ;;
    esac
  done
  cp "$fixture/$src" "$dest"
}
` + function + "\nverify_installer \"https://example.invalid/$installer_file\" \"$fixture/download/installer\" '?token=fixture'\n"
					require.NoError(t, os.WriteFile(filepath.Join(dir, "download", "installer"), payload, 0o600))
					command = exec.Command(binary, "--noprofile", "--norc", "-c", script, "verify-test", dir, name)
				} else {
					script := `param($Fixture, $Name)
$ErrorActionPreference = 'Stop'
function Start-BitsTransfer {
  param($Source, $Destination, $ErrorAction)
  if (([uri]$Source).Query -ne '?token=fixture') { throw 'missing mirror query' }
  Copy-Item -LiteralPath (Join-Path $Fixture ([uri]$Source).Segments[-1]) -Destination $Destination
}
` + function + "\nVerify-InstallerArtifact ('https://example.invalid/'+$Name) (Join-Path $Fixture 'download/installer') 'amd64' @{} '?token=fixture'\n"
					require.NoError(t, os.WriteFile(filepath.Join(dir, "download", "installer"), payload, 0o600))
					scriptFile := filepath.Join(dir, "test.ps1")
					require.NoError(t, os.WriteFile(scriptFile, []byte(script), 0o600))
					command = exec.Command(binary, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", scriptFile, dir, name)
				}
				command.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
				output, err := command.CombinedOutput()
				if scenario == "valid" {
					require.NoError(t, err, "%s", output)
				} else {
					require.Error(t, err, "%s", output)
				}
			})
		}
	}
}
