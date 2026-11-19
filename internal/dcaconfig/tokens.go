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

	"github.com/pelletier/go-toml/v2/unstable"
)

const Mask = "******"

var (
	ErrInvalid   = errors.New("cannot safely read DataWay configuration")
	ErrConflict  = errors.New("configuration changed; reopen the file before saving")
	ErrUnmatched = errors.New("enter a new token for the changed DataWay address")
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
	start, end                     int
	key, public, original, display string
	placeholder, mixed             bool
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
	originals := map[identity][]string{}
	for _, f := range oldFields {
		id := identity{f.key, f.public}
		originals[id] = append(originals[id], f.original)
	}
	counts := map[identity]int{}
	for _, f := range fields {
		counts[identity{f.key, f.public}]++
	}
	for i, f := range fields {
		fields[i].display = f.original
		if f.mixed {
			return "", ErrUnmatched
		}
		id := identity{f.key, f.public}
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

// Keep the surrounding TOML (comments, order, whitespace and unrelated settings)
// byte-for-byte. Node.Data contains the decoded value even for escaped TOML strings.
func tokenFields(text string) ([]field, error) {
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
			fields = appendFields(fields, table, n, body)
		}
	}
	if p.Error() != nil {
		// Keep unrelated collector drafts editable, but never expose a partial
		// parse of a file that may contain DataWay settings.
		for line := range strings.Lines(body) {
			if end := strings.IndexAny(line, "=#"); end >= 0 {
				line = line[:end]
			}
			if possibleDatawayKey.MatchString(line) {
				return nil, ErrInvalid
			}
		}
		return nil, nil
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

func appendFields(fields []field, key string, n *unstable.Node, text string) []field {
	value := string(n.Data)
	public := value
	protected, placeholder := false, false
	switch n.Kind { //nolint:exhaustive // Visit only TOML settings and string values.
	case unstable.KeyValue:
		return appendFields(fields, keyPath(key, n), n.Value(), text)
	case unstable.Array, unstable.InlineTable:
		for it := n.Children(); it.Next(); {
			fields = appendFields(fields, key, it.Node(), text)
		}
		return fields
	case unstable.String:
		switch key {
		case "/dataway/token":
			if value != "" {
				public = Mask
				protected, placeholder = true, value == Mask
			}
		case "/dataway/urls", "/dataway/url", "/aggregator/endpoints":
			public, protected, placeholder = maskURL(value)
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
	if len(raw) == len(value)+2 && raw[1:len(raw)-1] == value {
		display = raw[:1] + public + raw[len(raw)-1:]
	} else {
		b, _ := json.Marshal(public) // a string always encodes
		display = string(b)
	}
	return append(fields, field{start, end, key, public, raw, display, placeholder, placeholder && public != value})
}

func maskURL(value string) (string, bool, bool) {
	// DataWay uses url.ParseRequestURI, which keeps a literal '#' in the query.
	address, query, ok := strings.Cut(value, "?")
	if !ok {
		return value, false, false
	}
	found, hidden := false, false
	params := strings.Split(query, "&")
	for i, param := range params {
		key, token, hasValue := strings.Cut(param, "=")
		decoded, err := url.QueryUnescape(key)
		if hasValue && token != "" && err == nil && strings.EqualFold(decoded, "token") {
			found = true
			hidden = hidden || token == Mask
			params[i] = key + "=" + Mask
		}
	}
	return address + "?" + strings.Join(params, "&"), found, hidden
}
