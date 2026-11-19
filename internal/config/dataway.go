// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package config

import (
	"encoding/json"
	"fmt"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/dataway"
)

func (c *Config) setupDataway() error {
	if c.Dataway == nil {
		return fmt.Errorf("dataway config is empty")
	}

	// 如果 env 已传入了 dataway 配置, 则不再追加老的 dataway 配置,
	// 避免俩边配置了同样的 dataway, 造成数据混乱
	if c.Dataway.DeprecatedURL != "" && len(c.Dataway.URLs) == 0 {
		c.Dataway.URLs = []string{c.Dataway.DeprecatedURL}
	}

	if len(c.Dataway.URLs) > 0 && c.Dataway.URLs[0] == datakit.DatawayDisableURL {
		c.RunMode = datakit.ModeDev
		return nil
	} else {
		c.RunMode = datakit.ModeNormal
	}

	c.Dataway.Hostname = c.hostname

	if c.ProtectMode && c.Dataway.MaxRawBodySize < dataway.MinimalRawBodySize {
		l.Infof("under protect mode, max-raw-body-size(%d) too small, reset to %d",
			c.Dataway.MaxRawBodySize, dataway.MinimalRawBodySize)
		c.Dataway.MaxRawBodySize = dataway.MinimalRawBodySize
	}

	l.Infof("setup dataway with global host tags %q, election tags %q",
		c.GlobalHostTags, c.Election.Tags)

	if err := c.Dataway.Init(
		dataway.WithGlobalTags(c.GlobalHostTags, c.Election.Tags),
	); err != nil {
		return err
	}

	return nil
}

// DCARegistrationConfig supplies the DataWay destination for DCA's host status reports.
func (c *Config) DCARegistrationConfig() string {
	if c.Dataway == nil {
		return "{}"
	}
	dest := c.Dataway.DeprecatedURL
	if len(c.Dataway.URLs) > 0 {
		dest = c.Dataway.URLs[0]
	}

	payload, _ := json.Marshal(struct {
		URL string `json:"dataway_url,omitempty"`
	}{URL: dest})
	return string(payload)
}
