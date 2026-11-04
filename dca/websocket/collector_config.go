// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package websocket

import (
	"fmt"
	"regexp"

	"github.com/BurntSushi/toml"
)

const (
	CollectorConfigAction  = "collector_config_action"
	MaxCollectorConfigSize = 1024 * 1024
)

type CollectorConfigRequest struct {
	Operation string `json:"operation"`
	Input     string `json:"input"`
	FileName  string `json:"file_name"`
	Content   string `json:"content,omitempty"`
	Revision  string `json:"revision,omitempty"`
}

type CollectorConfigResult struct {
	Content  string `json:"content,omitempty"`
	Revision string `json:"revision"`
}

// ValidateCollectorConfigRequest restricts automation to one collector file.
// Main configuration, profiles and arbitrary host paths have separate APIs.
func ValidateCollectorConfigRequest(p CollectorConfigRequest) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$`).MatchString(p.Input) ||
		!regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}\.conf$`).MatchString(p.FileName) {
		return fmt.Errorf("input and file_name must name a collector and a .conf file without directories")
	}
	if len(p.Content) > MaxCollectorConfigSize {
		return fmt.Errorf("configuration exceeds 1 MiB")
	}
	switch p.Operation {
	case "read":
		return nil
	case "delete":
		if p.Content != "" {
			return fmt.Errorf("delete does not accept content")
		}
	case "create", "update":
		var document map[string]any
		if _, err := toml.Decode(p.Content, &document); err != nil {
			return fmt.Errorf("invalid TOML configuration")
		}
		collectors, ok := document["inputs"].(map[string]any)
		if !ok || len(document) != 1 || len(collectors) != 1 || collectors[p.Input] == nil {
			return fmt.Errorf("configuration must contain only inputs.%s", p.Input)
		}
	default:
		return fmt.Errorf("operation must be read, create, update or delete")
	}
	if (p.Operation == "update" || p.Operation == "delete") &&
		!regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(p.Revision) {
		return fmt.Errorf("update and delete require the current SHA-256 revision")
	}
	if p.Operation == "create" && p.Revision != "" {
		return fmt.Errorf("create does not accept a revision")
	}
	return nil
}
