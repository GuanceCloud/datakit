// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/gobwas/glob"
)

type sourceMultilineRule struct {
	source  string
	pattern string
	matcher glob.Glob
}

type sourceMultilineRules []sourceMultilineRule

// UnmarshalJSON preserves declaration order for overlapping source globs.
func (rules *sourceMultilineRules) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	token, err := dec.Token()
	if err != nil {
		return err
	}
	if token == nil {
		*rules = nil
		return nil
	}
	if token != json.Delim('{') {
		return fmt.Errorf("expected a source-to-multiline JSON object")
	}

	parsed := make(sourceMultilineRules, 0)
	positions := make(map[string]int)
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		source := token.(string)
		var pattern string
		if err := dec.Decode(&pattern); err != nil {
			return err
		}
		if pos, ok := positions[source]; ok {
			// Match JSON map semantics: last value wins, keeping the first position.
			parsed[pos].pattern = pattern
			continue
		}
		matcher, err := glob.Compile(source)
		if err != nil {
			return fmt.Errorf("invalid source glob: %w", err)
		}
		positions[source] = len(parsed)
		parsed = append(parsed, sourceMultilineRule{source: source, pattern: pattern, matcher: matcher})
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	*rules = parsed
	return nil
}
