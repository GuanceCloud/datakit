// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

// Package artifacttest supplies ephemeral signing keys for installation tests.
package artifacttest

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"os"
	"sync"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
)

var testKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

func Key(tb testing.TB) *rsa.PrivateKey {
	tb.Helper()
	key, err := testKey()
	if err != nil {
		tb.Fatal(err)
	}
	return key
}

func PublicKey(tb testing.TB) string {
	tb.Helper()
	der, err := x509.MarshalPKIXPublicKey(&Key(tb).PublicKey)
	if err != nil {
		tb.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// Trust changes a process-wide build setting; callers must not run in parallel.
func Trust(tb testing.TB) {
	tb.Helper()
	old := artifact.TrustedPublicKeys
	artifact.TrustedPublicKeys = PublicKey(tb)
	tb.Cleanup(func() { artifact.TrustedPublicKeys = old })
}

func Sign(tb testing.TB, data []byte, identity artifact.Identity) ([]byte, []byte) {
	tb.Helper()
	manifest, signature, err := artifact.Sign(bytes.NewReader(data), identity, Key(tb))
	if err != nil {
		tb.Fatal(err)
	}
	return manifest, signature
}

func SignFile(tb testing.TB, filename string, identity artifact.Identity) {
	tb.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		tb.Fatal(err)
	}
	manifest, signature := Sign(tb, data, identity)
	if err := os.WriteFile(filename+artifact.ManifestSuffix, manifest, 0o600); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filename+artifact.SignatureSuffix, signature, 0o600); err != nil {
		tb.Fatal(err)
	}
}
