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

	"github.com/GuanceCloud/cliutils/logger"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const (
	datawayElectionIntervalDefault  = 4
	operatorElectionIntervalDefault = 3
)

var (
	log            = logger.DefaultSLogger("dk-election")
	CurrentElected = "<checking...>"

	currentElection *leaderElection // Set at startup before Git sync and HTTP reloads start.
	chStatus        = make(chan statusRequest)
)

type statusRequest struct {
	status ElectionStatus
	done   chan struct{}
}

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
	currentElection = instance
	if instance == nil || instance.status == StatusBanned {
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

	instance := newLeaderElection(&opt, inputs.PrepareElectionInputs())
	// Send the initial pause before the caller starts inputs, including when
	// the name whitelist rejects this node below.
	instance.setPluginsRunning(false)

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
		instance.status = status
		return instance
	}

	log.Infof("election provider=%s namespace=%q id=%q", opt.provider, opt.namespace, opt.id)

	return instance
}

// DetachInputs revokes leadership while the old collectors can still handle Pause.
func DetachInputs() {
	if currentElection != nil {
		currentElection.detachPlugins()
	}
}

// ReloadInputs applies the current leadership before the new collectors start.
func ReloadInputs() error {
	if currentElection != nil {
		return currentElection.replacePlugins(inputs.PrepareElectionInputs())
	}
	return nil
}

func SetStatus(s ElectionStatus) error {
	req := statusRequest{status: s, done: make(chan struct{})}
	select {
	case chStatus <- req:
		<-req.done
		return nil
	default:
		return fmt.Errorf("busy or election not enabled")
	}
}
