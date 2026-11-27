// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package downloader wrap HTTP download function
package downloader

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	humanize "github.com/dustin/go-humanize"

	cp "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/colorprint"
)

var CurDownloading string

type WriteCounter struct {
	Total   uint64
	current uint64
	last    float64
}

func (wc *WriteCounter) Write(p []byte) (int, error) {
	n := len(p)
	wc.current += uint64(n)
	wc.last += float64(n)
	wc.PrintProgress()
	if n > 0 && wc.current >= wc.Total {
		cp.Println()
	}
	return n, nil
}

func (wc *WriteCounter) PrintProgress() {
	if wc.last > float64(wc.Total)*0.01 || wc.current == wc.Total { // update progress-bar each 1%
		cp.Printf("\r%s", strings.Repeat(" ", 100)) //nolint:gomnd
		cp.Printf("\rDownloading(% 7s)... %s/%s", CurDownloading, humanize.Bytes(wc.current), humanize.Bytes(wc.Total))
		wc.last = 0.0
	}
}

// Extract unzip files from @r to directory @to.
func Extract(r io.Reader, to string) error {
	return extract(r, to, nil)
}

// ExtractResources prevents unsigned resources from replacing signed programs.
// subtree confines shared data to data/; an empty subtree uses a dedicated
// resource destination, such as the APM library directory.
func ExtractResources(r io.Reader, to, subtree string) error {
	return extract(r, to, func(name string) error {
		if err := CheckResourcePath(name, subtree); err != nil {
			return err
		}
		// Resource directories are installer-owned. Reject existing directory
		// links rather than following them into program directories or outside.
		base := filepath.Clean(to)
		for dir := filepath.Join(base, filepath.Dir(name)); ; dir = filepath.Dir(dir) {
			info, err := os.Lstat(dir)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			// Lstat reports Windows junctions as irregular files, not symlinks.
			if err == nil && !info.IsDir() {
				return fmt.Errorf("unsupported resource directory: %s", dir)
			}
			if dir == base {
				return nil
			}
		}
	})
}

// CheckResourcePath is also used by offline preflight before services stop.
func CheckResourcePath(name, subtree string) error {
	name = path.Clean(strings.ReplaceAll(name, `\`, "/"))
	if !filepath.IsLocal(name) || strings.Contains(name, ":") {
		return fmt.Errorf("invalid resource path %q", name)
	}
	// macOS tar may add the ._data AppleDouble metadata file at archive root.
	if subtree != "" && name != "." && name != subtree && name != "._"+subtree && !strings.HasPrefix(name, subtree+"/") {
		return fmt.Errorf("resource path %q must be inside %s", name, subtree)
	}
	base := strings.ToLower(strings.TrimRight(filepath.Base(filepath.Clean(name)), ". "))
	switch base {
	case "datakit", "datakit.exe", "dk_upgrader", "dk_upgrader.exe":
		return fmt.Errorf("unsigned resource cannot contain program %q", name)
	}
	return nil
}

//nolint:cyclop
func extract(r io.Reader, to string, checkPath func(string) error) error {
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("gzip.NewReader: %w", err)
	}

	defer gzr.Close() //nolint:errcheck

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("tr.Next(): %w", err)
		}

		if hdr == nil {
			continue
		}
		if checkPath != nil {
			if err := checkPath(hdr.Name); err != nil {
				return err
			}
		}

		target := filepath.Join(to, hdr.Name) //nolint:gosec

		switch hdr.Typeflag {
		case tar.TypeDir:
			if _, err := os.Stat(target); err != nil {
				if err := os.MkdirAll(target, os.ModePerm); err != nil {
					return fmt.Errorf("MkdirAll: %w", err)
				}
			}

		case tar.TypeReg:
			if err := WriteFileAtomic(tr, target, os.FileMode(hdr.Mode)); err != nil {
				return err
			}

		default:
			return fmt.Errorf("unexpected file %s", target)
		}
	}
}

// WriteFileAtomic completes a temporary file before replacing the destination.
// A read failure or a Windows file lock leaves the existing file intact.
func WriteFileAtomic(r io.Reader, target string, mode os.FileMode) error {
	target = filepath.Clean(target)

	if err := os.MkdirAll(filepath.Dir(target), os.ModePerm); err != nil {
		return fmt.Errorf("MkdirAll: %w", err)
	}

	f, err := os.CreateTemp(filepath.Dir(target), ".dl.tmp.")
	if err != nil {
		return fmt.Errorf("CreateTemp: %w", err)
	}
	tmpName := f.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if _, err := io.Copy(f, r); err != nil { //nolint:gosec
		_ = f.Close()
		return fmt.Errorf("io.Copy: %w", err)
	}

	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return fmt.Errorf("chmod: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("on Close(): %w", err)
	}

	if err := replaceFile(tmpName, target); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// DisplayURL keeps the download location useful in progress and error messages.
func DisplayURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid URL>"
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	return u.String()
}

// net/http includes the target in url.Error, and a malformed redirect can put
// a second URL in the underlying error. Keep ordinary transport errors intact.
func requestError(err error) error {
	var e *url.Error
	if !errors.As(err, &e) {
		return err
	}
	safe := *e
	safe.URL = DisplayURL(e.URL)
	if strings.ContainsAny(e.Err.Error(), "?@") {
		safe.Err = errors.New("invalid request or redirect URL")
	}
	return &safe
}

// HTTPStatusError reports an unsuccessful HTTP response without consuming its body.
type HTTPStatusError struct {
	URL        string
	Status     string
	StatusCode int
}

func httpStatusError(raw string, code int) *HTTPStatusError {
	return &HTTPStatusError{
		URL:        DisplayURL(raw),
		Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
		StatusCode: code,
	}
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("download %s: HTTP %s", e.URL, e.Status)
}

func Download(cli *http.Client, from, to string, progress, downloadOnly bool) error {
	return download(cli, from, to, progress, downloadOnly, Extract)
}

// DownloadResources downloads unsigned data and auxiliary libraries over the
// configured transport, without allowing them to overwrite signed programs.
func DownloadResources(cli *http.Client, from, to, subtree string, progress, downloadOnly bool) error {
	return download(cli, from, to, progress, downloadOnly, func(r io.Reader, to string) error {
		return ExtractResources(r, to, subtree)
	})
}

func download(cli *http.Client, from, to string, progress, downloadOnly bool, extractArchive func(io.Reader, string) error) error {
	req, err := http.NewRequest("GET", from, nil)
	if err != nil {
		return requestError(err)
	}

	req.Header.Add("Accept-Encoding", "gzip")

	resp, err := cli.Do(req)
	if err != nil {
		return requestError(err)
	}

	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return httpStatusError(from, resp.StatusCode)
	}
	progbar := &WriteCounter{
		Total: uint64(resp.ContentLength),
	}

	if downloadOnly {
		if to == "" {
			to = filepath.Base(req.URL.Path)
		}
		return doDownload(io.TeeReader(resp.Body, progbar), to)
	}

	if !progress {
		return extractArchive(resp.Body, to)
	}

	return extractArchive(io.TeeReader(resp.Body, progbar), to)
}

func doDownload(r io.Reader, to string) error {
	return WriteFileAtomic(r, to, os.ModePerm)
}
