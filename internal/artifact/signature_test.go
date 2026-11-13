// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package artifact_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
)

func TestAuthenticatedArtifact(t *testing.T) {
	identity := artifact.Identity{Kind: "datakit", Version: "2.18.0", OS: "linux", Arch: "arm64", Name: "datakit.tar.gz"}
	payload := []byte("authentic artifact")
	data, signature := artifacttest.Sign(t, payload, identity)
	verifier, err := artifact.ParsePublicKeys(artifacttest.PublicKey(t))
	require.NoError(t, err)
	m, err := verifier.Verify(data, signature, identity)
	require.NoError(t, err)
	require.NoError(t, m.Check(io.Discard, bytes.NewReader(payload)))
	for _, content := range [][]byte{[]byte("substitute artifact"), payload[:len(payload)-1], append(append([]byte(nil), payload...), 'x')} {
		require.Error(t, m.Check(io.Discard, bytes.NewReader(content)))
	}
	for _, field := range []string{"kind", "version", "os", "arch", "name"} {
		t.Run(field, func(t *testing.T) {
			want := identity
			switch field {
			case "kind":
				want.Kind = "installer"
			case "version":
				want.Version = "2.19.0"
			case "os":
				want.OS = "windows"
			case "arch":
				want.Arch = "amd64"
			case "name":
				want.Name = "other.tar.gz"
			}
			_, err := verifier.Verify(data, signature, want)
			require.ErrorContains(t, err, "identity")
		})
	}
	_, err = verifier.Verify(bytes.Replace(data, []byte("2.18.0"), []byte("2.19.0"), 1), signature, identity)
	require.ErrorContains(t, err, "signature")
	badSignature := append([]byte(nil), signature...)
	badSignature[0] ^= 1
	_, err = verifier.Verify(data, badSignature, identity)
	require.ErrorContains(t, err, "signature")
	_, err = artifact.ParsePublicKeys("")
	require.ErrorContains(t, err, "no trusted")
}

func TestOpenSSLInteroperability(t *testing.T) {
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("OpenSSL is required")
	}
	dir := t.TempDir()
	privateFile, publicFile := filepath.Join(dir, "private.pem"), filepath.Join(dir, "public.pem")
	output, err := exec.Command(openssl, "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", privateFile).CombinedOutput()
	require.NoError(t, err, "%s", output)
	output, err = exec.Command(openssl, "pkey", "-in", privateFile, "-pubout", "-out", publicFile).CombinedOutput()
	require.NoError(t, err, "%s", output)
	key, err := artifact.ReadPrivateKey(privateFile)
	require.NoError(t, err)
	identity := artifact.Identity{Kind: "installer", Version: "2.18.0", OS: "linux", Arch: "arm64", Name: "installer"}
	data, signature, err := artifact.Sign(bytes.NewReader([]byte("installer bytes")), identity, key)
	require.NoError(t, err)
	manifestFile, signatureFile := filepath.Join(dir, "manifest"), filepath.Join(dir, "signature")
	require.NoError(t, os.WriteFile(manifestFile, data, 0o600))
	require.NoError(t, os.WriteFile(signatureFile, signature, 0o600))
	output, err = exec.Command(openssl, "dgst", "-sha256", "-verify", publicFile, "-signature", signatureFile, manifestFile).CombinedOutput()
	require.NoError(t, err, "%s", output)
	output, err = exec.Command(openssl, "dgst", "-sha256", "-sign", privateFile, "-out", signatureFile, manifestFile).CombinedOutput()
	require.NoError(t, err, "%s", output)
	signature, err = os.ReadFile(signatureFile)
	require.NoError(t, err)
	public, err := os.ReadFile(publicFile)
	require.NoError(t, err)
	encoded, err := artifact.EncodePublicKeys(public)
	require.NoError(t, err)
	verifier, err := artifact.ParsePublicKeys(encoded)
	require.NoError(t, err)
	_, err = verifier.Verify(data, signature, identity)
	require.NoError(t, err)
}

func TestSigningKeyRotation(t *testing.T) {
	oldKey := artifacttest.Key(t)
	newKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	identity := artifact.Identity{Kind: "datakit", Version: "2.18.0", OS: "linux", Arch: "arm64", Name: "datakit.tar.gz"}
	var publicPEMs, signatures [][]byte
	var manifest []byte
	for _, key := range []*rsa.PrivateKey{oldKey, newKey} {
		der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		require.NoError(t, err)
		publicPEMs = append(publicPEMs, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		data, signature, err := artifact.Sign(bytes.NewReader([]byte("release")), identity, key)
		require.NoError(t, err)
		manifest = data
		signatures = append(signatures, signature)
	}
	for _, tc := range []struct {
		name   string
		public []byte
		accept [2]bool
	}{
		{name: "old client", public: publicPEMs[0], accept: [2]bool{true, false}},
		{name: "transition client", public: bytes.Join(publicPEMs, nil), accept: [2]bool{true, true}},
		{name: "new client", public: publicPEMs[1], accept: [2]bool{false, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := artifact.EncodePublicKeys(tc.public)
			require.NoError(t, err)
			verifier, err := artifact.ParsePublicKeys(encoded)
			require.NoError(t, err)
			for i, signature := range signatures {
				_, err := verifier.Verify(manifest, signature, identity)
				if tc.accept[i] {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "signature")
				}
			}
		})
	}
}

func TestOfflineVerificationUsesPrivateCopy(t *testing.T) {
	artifacttest.Trust(t)
	identity := artifact.Identity{Kind: "datakit", Version: "2.18.0", OS: "linux", Arch: "arm64", Name: "datakit.tar.gz"}
	source := filepath.Join(t.TempDir(), "datakit.tar.gz")
	require.NoError(t, os.WriteFile(source, []byte("original verified content"), 0o600))
	artifacttest.SignFile(t, source, identity)
	verified, err := artifact.VerifyLocal(source, identity)
	require.NoError(t, err)
	stagedName := verified.Name()
	require.NoError(t, os.WriteFile(source, []byte("replaced after verification"), 0o600))
	content, err := io.ReadAll(verified)
	require.NoError(t, err)
	require.Equal(t, "original verified content", string(content))
	require.NoError(t, verified.Close())
	_, err = os.Stat(stagedName)
	require.True(t, os.IsNotExist(err))
}
