// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package dcaconfig prepares editable DataKit configuration for the DCA browser.
package dcaconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/sensitive"
)

const Mask = "******"

var (
	ErrInvalid          = errors.New("cannot safely read DataWay configuration")
	ErrConflict         = errors.New("configuration changed; reopen the file before saving")
	ErrUnmatched        = errors.New("enter a new token for the changed DataWay address")
	plainWorkspaceToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$|^[A-Za-z0-9_-]{8}\*{6}[A-Za-z0-9_-]{4}$`)
	// An invalid draft may contain a quoted table name with Unicode escapes.
	possibleDatawayKey = regexp.MustCompile(`(?i)dataway|aggregator|\\u[0-9a-f]{4}`)
)

type View struct {
	Content  string `json:"content"`
	Revision string `json:"revision"`
}

type Edit struct {
	Revision  string `json:"revision,omitempty"`
	Path      string `json:"path"`
	Config    string `json:"config"`
	IsNew     bool   `json:"isNew"`
	InputName string `json:"inputName"`
	IsForce   bool   `json:"isForce"` // whether to force save, default false
}

type field struct {
	start, end                             int
	key, public, legacy, original, display string
	placeholder, mixed                     bool
}

func (e Edit) NeedsMerge() bool {
	if e.Revision != "" {
		return true
	}
	fields, err := tokenFields(e.Config)
	return err != nil || slices.ContainsFunc(fields, func(f field) bool { return f.placeholder })
}

func Read(text string) (View, error) {
	fields, err := tokenFields(text)
	if err != nil {
		return View{}, err
	}
	sum := sha256.Sum256([]byte(text))
	return View{Content: render(text, fields), Revision: hex.EncodeToString(sum[:])}, nil
}

// MaskConfigTokens fully hides token fields and URL token parameters in diagnostic copies.
func MaskConfigTokens(text string) (string, error) {
	fields, err := parseTokenFields(text, true)
	if err != nil {
		return "", err
	}
	return render(text, fields), nil
}

// Merge resolves placeholders only against the same setting and public endpoint
// in the current file. Removing a URL or supplying a new token is an ordinary edit.
func Merge(edited, current, revision string) (string, error) {
	sum := sha256.Sum256([]byte(current))
	if revision != "" && revision != hex.EncodeToString(sum[:]) {
		return "", ErrConflict
	}
	fields, err := tokenFields(edited)
	if err != nil {
		return "", err
	}
	oldFields, err := tokenFields(current)
	if err != nil {
		return "", err
	}
	type identity struct{ key, public string }
	// Edits opened by an older client use the all-star identity for every
	// endpoint. New views can distinguish tokens on the same endpoint.
	hasPreview := slices.ContainsFunc(fields, func(f field) bool {
		return f.placeholder && f.public != f.legacy
	})
	identityOf := func(f field) identity {
		if hasPreview {
			return identity{f.key, f.public}
		}
		return identity{f.key, f.legacy}
	}
	originals := map[identity][]string{}
	for _, f := range oldFields {
		id := identityOf(f)
		originals[id] = append(originals[id], f.original)
	}
	counts := map[identity]int{}
	for _, f := range fields {
		counts[identityOf(f)]++
	}
	for i, f := range fields {
		fields[i].display = f.original
		if f.mixed {
			return "", ErrUnmatched
		}
		id := identityOf(f)
		candidates := originals[id]
		if f.placeholder {
			if len(candidates) == 0 || counts[id] != len(candidates) {
				return "", ErrUnmatched
			}
			fields[i].display = candidates[0]
		}
		if len(candidates) > 0 {
			originals[id] = candidates[1:]
		}
		counts[id]--
	}
	return render(edited, fields), nil
}

func render(text string, fields []field) string {
	var out strings.Builder
	start := 0
	for _, f := range fields {
		out.WriteString(text[start:f.start])
		out.WriteString(f.display)
		start = f.end
	}
	out.WriteString(text[start:])
	return out.String()
}

func tokenFields(text string) ([]field, error) {
	fields, err := parseTokenFields(text, false)
	if err == nil {
		return fields, nil
	}
	// Keep unrelated collector drafts editable, but never expose a partial
	// parse of a file that may contain DataWay settings.
	for line := range strings.Lines(text) {
		if end := strings.IndexAny(line, "=#"); end >= 0 {
			line = line[:end]
		}
		if possibleDatawayKey.MatchString(line) {
			return nil, err
		}
	}
	return nil, nil
}

// Keep the surrounding TOML (comments, order, whitespace and unrelated settings)
// byte-for-byte. Node.Data contains the decoded value even for escaped TOML strings.
func parseTokenFields(text string, diagnostic bool) ([]field, error) {
	body := strings.TrimPrefix(text, "\uFEFF")
	var p unstable.Parser
	p.Reset([]byte(body))
	var fields []field
	table := ""
	for p.NextExpression() {
		n := p.Expression()
		if n.Kind == unstable.Table || n.Kind == unstable.ArrayTable {
			table = keyPath("", n)
		} else {
			fields = appendFields(fields, table, n, body, diagnostic)
		}
	}
	if p.Error() != nil {
		return nil, ErrInvalid
	}
	for i := range fields {
		fields[i].start += len(text) - len(body)
		fields[i].end += len(text) - len(body)
	}
	return fields, nil
}

func keyPath(prefix string, n *unstable.Node) string {
	for it := n.Key(); it.Next(); {
		part := string(it.Node().Data)
		// Match TOML struct tags the same way as the DataKit configuration decoder.
		for _, tag := range [...]string{"dataway", "aggregator", "urls", "url", "token", "endpoints"} {
			if strings.EqualFold(part, tag) {
				part = tag
				break
			}
		}
		prefix += "/" + url.PathEscape(part)
	}
	return prefix
}

func appendFields(fields []field, key string, n *unstable.Node, text string, diagnostic bool) []field {
	value := string(n.Data)
	public, legacy := value, value
	protected, placeholder := false, false
	switch n.Kind { //nolint:exhaustive // Visit only TOML settings and string values.
	case unstable.KeyValue:
		return appendFields(fields, keyPath(key, n), n.Value(), text, diagnostic)
	case unstable.Array, unstable.InlineTable:
		for it := n.Children(); it.Next(); {
			fields = appendFields(fields, key, it.Node(), text, diagnostic)
		}
		return fields
	case unstable.String:
		switch {
		case key == "/dataway/token" || (diagnostic && strings.HasSuffix(key, "/token")):
			if value != "" {
				public, legacy = maskWorkspaceToken(value), Mask
				protected, placeholder = true, strings.Contains(value, Mask)
			}
		case key == "/dataway/urls" || key == "/dataway/url" || key == "/aggregator/endpoints":
			masked := maskURL(value)
			public, legacy = masked.public, masked.legacy
			protected, placeholder = masked.found, masked.placeholder
		case diagnostic:
			// Collector strings can contain a single URL or a script with embedded URLs.
			if strings.ContainsAny(value, " \t\r\n") {
				legacy = sensitive.RedactBugReportString(value, []string{"dataway"})
			} else {
				address, _, _ := strings.Cut(value, "#")
				legacy = maskURL(address).legacy + value[len(address):]
			}
			protected = legacy != value
		default:
			return fields
		}
	default:
		return fields
	}
	if !protected {
		return fields
	}
	start, end := int(n.Raw.Offset), int(n.Raw.Offset+n.Raw.Length)
	raw := text[start:end]
	// Preserve the existing quote style whenever the literal has no escapes.
	var display string
	if diagnostic {
		b, _ := toml.Marshal(legacy) // a string always encodes
		return append(fields, field{start: start, end: end, display: string(b)})
	}
	if len(raw) == len(value)+2 && raw[1:len(raw)-1] == value {
		display = raw[:1] + public + raw[len(raw)-1:]
	} else {
		b, _ := json.Marshal(public) // a string always encodes
		display = string(b)
	}
	return append(fields, field{start, end, key, public, legacy, raw, display, placeholder, placeholder && public != value})
}

// MaskDatawayURL masks workspace tokens in a configured DataWay endpoint for display.
func MaskDatawayURL(value string) string {
	return maskURL(value).public
}

func maskWorkspaceToken(value string) string {
	if len(value) <= 12 || !plainWorkspaceToken.MatchString(value) {
		return Mask
	}
	return value[:8] + Mask + value[len(value)-4:]
}

type maskedURL struct {
	public, legacy     string
	found, placeholder bool
}

func maskURL(value string) maskedURL {
	// DataWay uses url.ParseRequestURI, which keeps a literal '#' in the query.
	address, query, ok := strings.Cut(value, "?")
	if !ok {
		return maskedURL{public: value, legacy: value}
	}
	var result maskedURL
	params := strings.Split(query, "&")
	legacy := slices.Clone(params)
	for i, param := range params {
		key, token, hasValue := strings.Cut(param, "=")
		decoded, err := url.QueryUnescape(key)
		if hasValue && token != "" && err == nil && strings.EqualFold(decoded, "token") {
			result.found = true
			token, _ = url.QueryUnescape(token) // Malformed values are fully masked.
			result.placeholder = result.placeholder || strings.Contains(token, Mask)
			params[i] = key + "=" + maskWorkspaceToken(token)
			legacy[i] = key + "=" + Mask
		}
	}
	result.public = address + "?" + strings.Join(params, "&")
	result.legacy = address + "?" + strings.Join(legacy, "&")
	return result
}
