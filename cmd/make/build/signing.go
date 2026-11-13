// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package build

import (
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
)

const artifactKeySymbol = "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact.TrustedPublicKeys"

// Public keys are build inputs; the signing private key is read only at publish
// time. Unsigned local builds can compile, but cannot install or publish.
func artifactPublicKeys() (string, error) {
	filename := os.Getenv("DK_RELEASE_PUBLIC_KEYS_FILE")
	if filename == "" {
		if ReleaseType == ReleaseProduction || ReleaseType == ReleaseTesting {
			return "", fmt.Errorf("DK_RELEASE_PUBLIC_KEYS_FILE is required for release builds")
		}
		return "", nil
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return "", err
	}
	return artifact.EncodePublicKeys(data)
}

type scriptPublicKey struct{ DER, Modulus, Exponent string }

func artifactScriptKeys() ([]scriptPublicKey, error) {
	encoded, err := artifactPublicKeys()
	if err != nil {
		return nil, err
	}
	var keys []scriptPublicKey
	if encoded == "" {
		return keys, nil
	}
	publicKeys, err := artifact.ParsePublicKeys(encoded)
	if err != nil {
		return nil, err
	}
	encodedKeys := strings.Split(encoded, ",")
	for i, rsaKey := range publicKeys {
		keys = append(keys, scriptPublicKey{DER: encodedKeys[i],
			Modulus:  base64.StdEncoding.EncodeToString(rsaKey.N.Bytes()),
			Exponent: base64.StdEncoding.EncodeToString(big.NewInt(int64(rsaKey.E)).Bytes())})
	}
	return keys, nil
}

func releaseArtifactIdentity(name string) (artifact.Identity, bool) {
	id := artifact.Identity{Version: ReleaseVersion, OS: artifact.AnyPlatform, Arch: artifact.AnyPlatform, Name: name}
	switch {
	case name == "version":
		id.Kind = "version"
	case strings.HasPrefix(name, "install") && (strings.HasSuffix(name, ".sh") || strings.HasSuffix(name, ".ps1")):
		id.Kind = "script"
	default:
		for prefix, kind := range map[string]string{"installer-": "installer", "datakit-": "datakit", "datakit_lite-": "datakit_lite", "datakit_elinker-": "datakit_elinker", "dk_upgrader-": "upgrader"} {
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			parts := strings.Split(strings.TrimPrefix(name, prefix), "-")
			if len(parts) < 2 {
				continue
			}
			goos, goarch := parts[0], strings.TrimSuffix(strings.TrimSuffix(parts[1], ".tar.gz"), ".exe")
			if goos != "linux" && goos != "windows" && goos != "darwin" {
				continue
			}
			id.Kind, id.OS, id.Arch = kind, goos, goarch
			return id, true
		}
		return id, false
	}
	return id, true
}

// signReleaseArtifacts completes every signature before installation artifacts are uploaded.
// Sidecars use the remote identity, including versioned and legacy aliases.
func signReleaseArtifacts(files []ossFile) ([]ossFile, error) {
	encoded, err := artifactPublicKeys()
	if err != nil {
		return nil, err
	}
	buildKeys, err := os.ReadFile(filepath.Join(DistDir, ReleaseType, "artifact-public-keys"))
	if err != nil {
		return nil, fmt.Errorf("read trusted keys from build: %w", err)
	}
	if string(buildKeys) != encoded {
		return nil, fmt.Errorf("release public keys differ from those used to build the artifacts")
	}
	publicKeys, err := artifact.ParsePublicKeys(encoded)
	if err != nil {
		return nil, err
	}
	key, err := artifact.ReadPrivateKey(os.Getenv("DK_RELEASE_SIGNING_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(publicKeys, func(public *rsa.PublicKey) bool { return key.PublicKey.Equal(public) }) {
		return nil, fmt.Errorf("release signing key does not match trusted build keys")
	}
	dir := filepath.Join(DistDir, ReleaseType, "signatures")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var result, aliases []ossFile
	for _, file := range files {
		output := &result
		if file.remote == "version" || file.remote == "install.sh" || file.remote == "install.ps1" {
			output = &aliases
		}
		*output = append(*output, file)
		identity, ok := releaseArtifactIdentity(file.remote)
		if !ok {
			continue
		}
		f, err := os.Open(file.local)
		if err != nil {
			return nil, err
		}
		data, signature, signErr := artifact.Sign(f, identity, key)
		if err := errors.Join(signErr, f.Close()); err != nil {
			return nil, err
		}
		for suffix, payload := range map[string][]byte{artifact.ManifestSuffix: data, artifact.SignatureSuffix: signature} {
			local := filepath.Join(dir, file.remote+suffix)
			if err := os.WriteFile(local, payload, 0o600); err != nil {
				return nil, err
			}
			*output = append(*output, ossFile{remote: file.remote + suffix, local: local})
		}
	}
	// Publish mutable entry points only after versioned artifacts and sidecars.
	return append(result, aliases...), nil
}
