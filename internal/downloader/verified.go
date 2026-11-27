// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package downloader

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
)

// VerifiedFile owns a temporary artifact whose signature, identity, length and
// digest have been checked. Close removes the temporary file.
type VerifiedFile struct {
	*artifact.File
	Identity            artifact.Identity
	manifest, signature []byte
}

// Save preserves the signed sidecars for a subsequent offline installation.
// An empty destination uses the authenticated filename in the current directory.
func (f *VerifiedFile) Save(to string) error {
	if to == "" {
		to = f.Identity.Name
	}
	if err := WriteFileAtomic(f.File, to, 0o644); err != nil {
		return err
	}
	if err := WriteFileAtomic(bytes.NewReader(f.manifest), to+artifact.ManifestSuffix, 0o644); err != nil {
		return err
	}
	return WriteFileAtomic(bytes.NewReader(f.signature), to+artifact.SignatureSuffix, 0o644)
}

// FetchVerified stages a complete artifact without modifying the installation.
// HTTP sources remain usable for signed private mirrors; HTTPS redirects may
// not downgrade to HTTP. A missing signature is an error, never an opt-out.
func FetchVerified(cli *http.Client, from string, want artifact.Identity) (_ *VerifiedFile, err error) {
	keys, err := artifact.ParsePublicKeys(artifact.TrustedPublicKeys)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(from)
	if err != nil {
		return nil, requestError(err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("artifact URL must use HTTP or HTTPS")
	}
	if want.Name == "" {
		want.Name = path.Base(u.Path)
	}
	client := *cli
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many artifact redirects")
		}
		if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
			return errors.New("unsupported artifact redirect scheme")
		}
		if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("refusing HTTPS to HTTP artifact redirect")
		}
		if cli.CheckRedirect != nil {
			return cli.CheckRedirect(req, via)
		}
		return nil
	}
	get := func(suffix string) (*http.Response, error) {
		target := *u
		target.Path += suffix
		target.RawPath = ""
		req, err := http.NewRequest(http.MethodGet, target.String(), nil)
		if err != nil {
			return nil, requestError(err)
		}
		// Hash the published bytes, without HTTP content decoding.
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			return nil, requestError(err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, httpStatusError(target.String(), resp.StatusCode)
		}
		return resp, nil
	}
	read := func(suffix string, limit int64) ([]byte, error) {
		resp, err := get(suffix)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close() //nolint:errcheck
		return artifact.ReadBounded(resp.Body, limit)
	}
	data, err := read(artifact.ManifestSuffix, artifact.ManifestLimit)
	if err != nil {
		return nil, fmt.Errorf("download signed manifest: %w", err)
	}
	signature, err := read(artifact.SignatureSuffix, artifact.SignatureLimit)
	if err != nil {
		return nil, fmt.Errorf("download artifact signature: %w", err)
	}
	m, err := keys.Verify(data, signature, want)
	if err != nil {
		return nil, err
	}
	resp, err := get("")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	f, err := artifact.Stage(m, resp.Body)
	if err != nil {
		return nil, err
	}
	return &VerifiedFile{File: f, Identity: m.Identity, manifest: data, signature: signature}, nil
}
