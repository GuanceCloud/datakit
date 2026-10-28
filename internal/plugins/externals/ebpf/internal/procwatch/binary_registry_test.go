//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

func (r *binaryRegistry) Check(path string) (*binaryProbeState, uint64, bool, error) {
	identity, err := resolveBinaryIdentity(path)
	if err != nil {
		return nil, 0, false, err
	}
	return r.checkIdentity(identity)
}
