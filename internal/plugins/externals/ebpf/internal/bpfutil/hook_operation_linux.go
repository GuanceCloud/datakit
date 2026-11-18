//go:build linux

package bpfutil

import (
	"errors"
)

var errHookBusy = errors.New("probe attachment already pending or concurrency budget full")
var errHookCanceled = errors.New("probe attachment canceled by detach or runtime close")
var errHookCleanup = errors.New("runtime has unresolved probe detach failures")

// Keep admission until the actual operation finishes, including canceled reads.
// Repeated timeouts or runtime replacement cannot accumulate unlimited FDs.
var hookOperationSlots = make(chan struct{}, 8)

type hookOperation struct {
	epoch    uint64
	canceled bool // Protected by Runtime.mu.
}

func (r *Runtime) attachHook(spec HookSpec,
	prepare func(HookSpec) (*attachedProbe, func(), error),
	attach func(*attachedProbe) error, detach func(*attachedProbe) error,
) error {
	spec = normalizeProbeSpec(spec)
	key := probeKey(spec.ID)
	if err := r.retryRetiredProbes(); err != nil {
		return errors.Join(errHookCleanup, err)
	}
	r.mu.Lock()
	if r.closed || r.probesStopped {
		r.mu.Unlock()
		return errHookCanceled
	}
	if len(r.retiredProbes) != 0 {
		r.mu.Unlock()
		return errHookCleanup
	}
	if r.pendingHooks[key] != nil {
		r.mu.Unlock()
		return errHookBusy
	}
	if existing := r.dynamicProbes[key]; existing != nil && sameProbeSpec(existing.ProbeSpec, spec) {
		r.mu.Unlock()
		return nil
	}
	select {
	case hookOperationSlots <- struct{}{}:
	default:
		r.mu.Unlock()
		return errHookBusy
	}
	defer func() { <-hookOperationSlots }()
	probe, releaseProgram, err := prepare(spec)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	defer releaseProgram()
	operation := &hookOperation{epoch: r.hookEpoch}
	if r.pendingHooks == nil {
		r.pendingHooks = make(map[string]*hookOperation)
	}
	r.pendingHooks[key] = operation
	previous := r.dynamicProbes[key]
	delete(r.dynamicProbes, key) // Ownership transfers to this operation.
	r.mu.Unlock()

	// These can open/read an ELF, access tracefs or wait in the kernel. Neither
	// runtime map lookups nor Close is serialized behind that filesystem work.
	if previous != nil {
		err = detach(previous)
		if err != nil {
			r.mu.Lock()
			r.retireProbeLocked(previous)
			r.mu.Unlock()
		}
	}
	if err == nil {
		r.mu.RLock()
		allowed := !operation.canceled && !r.closed && operation.epoch == r.hookEpoch
		r.mu.RUnlock()
		if allowed {
			err = attach(probe)
		} else {
			err = errHookCanceled
		}
	}
	r.mu.Lock()
	allowed := !operation.canceled && !r.closed && operation.epoch == r.hookEpoch
	if err == nil && allowed {
		delete(r.pendingHooks, key)
		if r.dynamicProbes == nil {
			r.dynamicProbes = make(map[string]*attachedProbe)
		}
		r.dynamicProbes[key] = probe
	}
	r.mu.Unlock()
	if err != nil || !allowed {
		cleanupErr := detach(probe)
		r.mu.Lock()
		if cleanupErr != nil {
			r.retireProbeLocked(probe)
		}
		delete(r.pendingHooks, key)
		r.mu.Unlock()
		if err == nil {
			err = errHookCanceled
		}
		return errors.Join(err, cleanupErr)
	}
	return nil
}
