// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

// Package artifact authenticates installation artifacts before they are used.
package artifact

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	ManifestSuffix        = ".manifest"
	SignatureSuffix       = ".manifest.sig"
	ManifestLimit         = 4096
	SignatureLimit        = 1024
	MaxArtifactSize int64 = 8 << 30
	AnyPlatform           = "any"
	format                = "datakit-artifact-v1"
)

// TrustedPublicKeys is a comma-separated list of base64 PKIX RSA public keys,
// fixed by the build. Never populate it from downloaded metadata or runtime env.
// An unconfigured development build refuses installation and upgrade.
var TrustedPublicKeys string

// Identity binds signed bytes to their intended use. Name may be empty when
// checking a locally renamed offline artifact; all other fields are mandatory.
type Identity struct {
	Kind, Version, OS, Arch, Name string
}

type Manifest struct {
	Identity
	Size   int64
	SHA256 string
}

// PublicKeys is the trusted RSA key set embedded at build time.
type PublicKeys []*rsa.PublicKey

func ParsePublicKeys(encoded string) (PublicKeys, error) {
	if encoded == "" {
		return nil, errors.New("no trusted artifact signing public keys configured in this build")
	}
	var keys PublicKeys
	for _, value := range strings.Split(encoded, ",") {
		der, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil, errors.New("invalid artifact public key encoding")
		}
		key, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, errors.New("invalid artifact public key")
		}
		rsaKey, ok := key.(*rsa.PublicKey)
		if !ok || rsaKey.N.BitLen() < 2048 || rsaKey.N.BitLen() > 8192 {
			return nil, errors.New("artifact public keys must be RSA, 2048 through 8192 bits")
		}
		keys = append(keys, rsaKey)
	}
	return keys, nil
}

// EncodePublicKeys reads one or more PEM PKIX public keys for build-time use.
func EncodePublicKeys(data []byte) (string, error) {
	var keys []string
	for len(strings.TrimSpace(string(data))) > 0 {
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "PUBLIC KEY" {
			return "", errors.New("expected PEM PUBLIC KEY")
		}
		keys = append(keys, base64.StdEncoding.EncodeToString(block.Bytes))
		data = rest
	}
	encoded := strings.Join(keys, ",")
	_, err := ParsePublicKeys(encoded)
	return encoded, err
}

func ReadPrivateKey(filename string) (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	block, rest := pem.Decode(data)
	if block == nil || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, errors.New("expected one PEM signing private key")
	}
	var key any
	switch block.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	default:
		return nil, errors.New("expected PKCS8 or PKCS1 RSA signing private key")
	}
	if err != nil {
		return nil, errors.New("invalid signing private key")
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok || rsaKey.N.BitLen() < 2048 || rsaKey.N.BitLen() > 8192 {
		return nil, errors.New("signing key must be RSA, 2048 through 8192 bits")
	}
	if err := rsaKey.Validate(); err != nil {
		return nil, errors.New("invalid RSA signing private key")
	}
	return rsaKey, nil
}

// Sign produces a detached RSA PKCS#1 v1.5 / SHA-256 signature. The small,
// newline-delimited manifest can also be verified by OpenSSL and Windows .NET.
// This is not a shell script: no field is evaluated as code by a consumer.
func Sign(r io.Reader, identity Identity, key *rsa.PrivateKey) ([]byte, []byte, error) {
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(r, MaxArtifactSize+1))
	if err != nil {
		return nil, nil, err
	}
	m := Manifest{Identity: identity, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))}
	if err := m.validate(); err != nil {
		return nil, nil, err
	}
	data := []byte(strings.Join([]string{format, m.Kind, m.Version, m.OS, m.Arch, m.Name,
		strconv.FormatInt(m.Size, 10), m.SHA256, ""}, "\n"))
	digest := sha256.Sum256(data)
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	return data, signature, err
}

func (keys PublicKeys) Verify(data, signature []byte, want Identity) (Manifest, error) {
	var m Manifest
	if len(data) > ManifestLimit || len(signature) > SignatureLimit {
		return m, errors.New("artifact signature metadata exceeds limit")
	}
	digest := sha256.Sum256(data)
	valid := false
	for _, key := range keys {
		if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil {
			valid = true
			break
		}
	}
	if !valid {
		return m, errors.New("invalid artifact signature")
	}
	fields := strings.Split(string(data), "\n")
	if len(fields) != 9 || fields[0] != format || fields[8] != "" {
		return m, errors.New("invalid artifact manifest format")
	}
	m.Identity = Identity{Kind: fields[1], Version: fields[2], OS: fields[3], Arch: fields[4], Name: fields[5]}
	var err error
	m.Size, err = strconv.ParseInt(fields[6], 10, 64)
	if err != nil {
		return m, errors.New("invalid artifact size")
	}
	m.SHA256 = fields[7]
	if err := m.validate(); err != nil {
		return m, err
	}
	versionMatches := m.Version == want.Version || (want.Kind == "version" && want.Version == "")
	if m.Kind != want.Kind || !versionMatches || m.OS != want.OS || m.Arch != want.Arch ||
		(want.Name != "" && m.Name != want.Name) {
		return m, errors.New("artifact identity does not match requested kind, version, platform or filename")
	}
	return m, nil
}

func (m Manifest) validate() error {
	for _, value := range []string{m.Kind, m.Version, m.OS, m.Arch, m.Name} {
		if value == "" || len(value) > 255 || strings.ContainsAny(value, "\r\n\t /\\") || value == "." || value == ".." {
			return errors.New("invalid artifact identity")
		}
	}
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != sha256.Size || m.Size < 0 || m.Size > MaxArtifactSize {
		return errors.New("invalid artifact size or SHA-256")
	}
	return nil
}

// Check copies at most the signed size plus one byte and checks the digest.
// Callers must stage the output: it is untrusted until Check returns nil.
func (m Manifest) Check(dst io.Writer, src io.Reader) error {
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(src, m.Size+1))
	if err != nil {
		return err
	}
	if size != m.Size {
		return errors.New("artifact size mismatch")
	}
	if hex.EncodeToString(hash.Sum(nil)) != m.SHA256 {
		return errors.New("artifact SHA-256 mismatch")
	}
	return nil
}

func ReadBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("artifact metadata exceeds limit")
	}
	return data, nil
}

// VerifyLocal returns an open, verified file positioned at its start. The caller
// owns it and must close it. Verification copies into a private staging file:
// the original offline source can be mutable even while its handle is open.
func VerifyLocal(filename string, want Identity) (*File, error) {
	keys, err := ParsePublicKeys(TrustedPublicKeys)
	if err != nil {
		return nil, err
	}
	read := func(suffix string, limit int64) ([]byte, error) {
		f, err := os.Open(filename + suffix)
		if err != nil {
			return nil, err
		}
		defer f.Close() //nolint:errcheck
		return ReadBounded(f, limit)
	}
	data, err := read(ManifestSuffix, ManifestLimit)
	if err != nil {
		return nil, fmt.Errorf("read artifact manifest: %w", err)
	}
	signature, err := read(SignatureSuffix, SignatureLimit)
	if err != nil {
		return nil, fmt.Errorf("read artifact signature: %w", err)
	}
	m, err := keys.Verify(data, signature, want)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	return Stage(m, f)
}

// File owns private verified bytes. Close removes its temporary file.
type File struct{ *os.File }

func (f *File) Close() error {
	closeErr := f.File.Close()
	removeErr := os.Remove(f.Name())
	return errors.Join(closeErr, removeErr)
}

// Stage authenticates content while copying it to an installer-owned file.
// Consumers never use the original mutable source after verification.
func Stage(m Manifest, src io.Reader) (_ *File, err error) {
	f, err := os.CreateTemp("", "datakit-verified-*")
	if err != nil {
		return nil, err
	}
	result := &File{File: f}
	defer func() {
		if err != nil {
			_ = result.Close()
		}
	}()
	if err = m.Check(f, src); err != nil {
		return nil, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return result, nil
}
