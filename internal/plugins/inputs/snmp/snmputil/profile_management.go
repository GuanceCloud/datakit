// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmputil

import (
	"fmt"
	"regexp"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmprefiles"
	"gopkg.in/yaml.v2"
)

// ResetDefaultProfilesCache makes the next collector initialization read profiles
// from disk. Existing collectors retain their immutable profile definitions.
func ResetDefaultProfilesCache() {
	defaultProfilesMu.Lock()
	defer defaultProfilesMu.Unlock()
	globalProfileConfigMap = nil
}

// ValidateExtraProfile validates a proposed native profile without changing files
// or the running collectors. A nil content means deleting an existing override.
func ValidateExtraProfile(fileName string, content []byte) error {
	name := strings.TrimSuffix(fileName, ".yaml")
	defaults := getYamlDefaultProfiles()
	customs, err := getProfileDefinitions(snmprefiles.GetExtraProfilesRoot(), true)
	if err != nil {
		return err
	}
	raw := mergeProfiles(defaults, customs)
	if content == nil {
		delete(raw, name)
		if builtin, ok := defaults[name]; ok {
			raw[name] = builtin
		}
	} else {
		definition := newProfileDefinition()
		if len(strings.TrimSpace(string(content))) == 0 {
			return fmt.Errorf("profile content must not be empty")
		}
		if err := yaml.UnmarshalStrict(content, definition); err != nil {
			return fmt.Errorf("invalid profile YAML: %w", err)
		}
		if !strings.HasPrefix(name, "_") && len(definition.SysObjectIds) == 0 {
			return fmt.Errorf("sysobjectid is required for a device profile; prefix reusable templates with '_'")
		}
		oidPattern := regexp.MustCompile(`^\.?[0-9]+(?:\.(?:[0-9]+|\*))*$`)
		for _, oid := range definition.SysObjectIds {
			if !oidPattern.MatchString(oid) {
				return fmt.Errorf("invalid sysobjectid: %q", oid)
			}
		}
		raw[name] = profileConfig{Definition: *definition}
	}

	// Check the candidate and all profiles that inherit it. This also prevents
	// deleting a template that is still referenced by another profile.
	affected := map[string]bool{name: true}
	for changed := true; changed; {
		changed = false
		for key, profile := range raw {
			for _, base := range profile.Definition.Extends {
				if affected[strings.TrimSuffix(base, ".yaml")] && !affected[key] {
					affected[key], changed = true, true
				}
			}
		}
	}
	for key := range affected {
		profile, ok := raw[key]
		if !ok {
			continue
		}
		definition := profile.Definition.Copy()
		if err := recursivelyExpandBaseProfiles(key, definition, definition.Extends, nil, raw, defaults); err != nil {
			return fmt.Errorf("profile %s: %w", key, err)
		}
		NormalizeMetrics(definition.Metrics)
		errors := validateEnrichMetadata(definition.Metadata)
		errors = append(errors, ValidateEnrichMetrics(definition.Metrics)...)
		errors = append(errors, ValidateEnrichMetricTags(definition.MetricTags)...)
		if len(errors) > 0 {
			return fmt.Errorf("profile %s: %s", key, strings.Join(errors, "; "))
		}
	}
	if content != nil && !strings.HasPrefix(name, "_") {
		for key, profile := range raw {
			if key == name || strings.HasPrefix(key, "_") {
				continue
			}
			for _, oid := range raw[name].Definition.SysObjectIds {
				for _, other := range profile.Definition.SysObjectIds {
					if oid == other {
						return fmt.Errorf("sysobjectid %q is already used by profile %s.yaml", oid, key)
					}
				}
			}
		}
	}
	return nil
}
