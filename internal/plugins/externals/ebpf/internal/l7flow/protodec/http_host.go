//go:build linux
// +build linux

package protodec

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
)

func normalizeHTTPHost(host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return ""
	}

	switch parsedHost, port, err := net.SplitHostPort(host); {
	case err == nil:
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return ""
		}
		host = parsedHost
	case strings.Count(host, ":") == 1:
		idx := strings.LastIndex(host, ":")
		if idx > 0 && idx+1 < len(host) {
			if _, err := strconv.ParseUint(host[idx+1:], 10, 16); err == nil {
				host = host[:idx]
			}
		}
	case strings.Count(host, ":") > 1:
		host = strings.Trim(host, "[]")
		if _, err := netip.ParseAddr(host); err == nil {
			return ""
		}
	}

	host = strings.Trim(host, "[]")
	if host == "" {
		return ""
	}

	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	if !isValidHTTPHostName(host) {
		return ""
	}

	// Normalization can retain a slice of a much larger raw header or URL.
	return strings.Clone(host)
}

func isValidHTTPHostName(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}

	labelStart := 0
	for i := 0; i <= len(host); i++ {
		if i < len(host) && host[i] != '.' {
			c := host[i]
			switch {
			case c >= 'a' && c <= 'z':
			case c >= '0' && c <= '9':
			case c == '-' || c == '_':
			default:
				return false
			}
			continue
		}

		if i == labelStart || i-labelStart > 63 {
			return false
		}
		if host[labelStart] == '-' || host[i-1] == '-' {
			return false
		}
		labelStart = i + 1
	}

	return true
}
