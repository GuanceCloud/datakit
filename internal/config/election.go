// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package config

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/labels"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/election"
)

// ElectionNodeLabelChecker builds a startup check without contacting Kubernetes.
// The caller must serialize checks; a successfully created client is reused.
func (c *Config) ElectionNodeLabelChecker() (election.NodeLabelChecker, error) {
	return c.electionNodeLabelChecker(newKubernetesNodeLabelGetter)
}

func (c *Config) electionNodeLabelChecker(newGetter func() (kubernetesNodeLabelGetter, error)) (election.NodeLabelChecker, error) {
	if !c.Election.Enable || strings.TrimSpace(c.Election.NodeLabelSelector) == "" || !IsKubernetes() {
		return nil, nil
	}

	selector, err := labels.Parse(c.Election.NodeLabelSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid election node_label_selector: %w", err)
	}

	var getLabels kubernetesNodeLabelGetter
	return func(ctx context.Context) (bool, error) {
		nodeName, err := GetLocalNodeName()
		if err != nil {
			return false, err
		}
		if getLabels == nil {
			getLabels, err = newGetter()
			if err != nil {
				return false, err
			}
		}

		ctx, cancel := context.WithTimeout(ctx, kubernetesNodeLabelResolveTimeout)
		defer cancel()
		nodeLabels, err := getLabels(ctx, nodeName)
		if err != nil {
			return false, err
		}
		// A successful response with no labels is different from a failed GET:
		// negative selector requirements can match an empty label set.
		return selector.Matches(labels.Set(nodeLabels)), nil
	}, nil
}
