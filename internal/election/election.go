// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package election implements DataFlux central election client.
package election

import (
	"context"
	"fmt"
	"io"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"

	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const (
	datawayElectionIntervalDefault  = 4
	operatorElectionIntervalDefault = 3
)

var (
	log            = logger.DefaultSLogger("dk-election")
	CurrentElected = "<checking...>"

	chStatus = make(chan ElectionStatus) // blocking
)

type Puller interface {
	Election(namespace, id string, reqBody io.Reader) ([]byte, error)
	ElectionHeartbeat(namespace, id string, reqBody io.Reader) ([]byte, error)
}

type Election interface {
	Run()
}

func SetLog() {
	log = logger.SLogger("dk-election")
}

func Start(opts ...ElectionOption) {
	instance := prepareElection(opts...)
	if instance == nil {
		return
	}
	g := goroutine.G("election")
	g.Go(func(ctx context.Context) error {
		instance.Run()
		return nil
	})
}

func prepareElection(opts ...ElectionOption) *leaderElection {
	SetLog()

	opt := option{}
	for idx := range opts {
		opts[idx](&opt)
	}
	if opt.provider == "" {
		opt.provider = ProviderDataway
	}
	electionProviderInfoVec.WithLabelValues(string(opt.provider), opt.namespace).Set(1)

	if !opt.enabled {
		status := StatusDisabled
		electionStatusVec.WithLabelValues(CurrentElected, opt.id, opt.namespace, status.String()).Set(float64(status))
		log.Info("election not enabled.")
		return nil
	}

	instance := newLeaderElection(&opt, inputs.GetElectionInputs())
	// Send the initial pause before the caller starts inputs, including when
	// the name whitelist rejects this node below.
	instance.pausePlugins()

	isBanned := len(opt.nodeWhitelist) != 0
	for _, v := range opt.nodeWhitelist {
		if v == opt.id {
			isBanned = false
		}
	}

	if isBanned {
		status := StatusBanned
		electionStatusVec.WithLabelValues(CurrentElected, opt.id, opt.namespace, status.String()).Set(float64(status))
		log.Info("node is not whitelisted.")
		return nil
	}

	log.Infof("election provider=%s namespace=%q id=%q", opt.provider, opt.namespace, opt.id)

	return instance
}

func SetStatus(s ElectionStatus) error {
	select {
	case chStatus <- s:
		return nil
	default:
		return fmt.Errorf("busy or election not enabled")
	}
}
