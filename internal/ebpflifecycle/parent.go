// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ebpflifecycle

import (
	"os"
	"os/exec"
	"strconv"
)

const ParentFDEnv = "DKE_PARENT_FD"

// ParentPipe passes only the read end to the child. The parent's write end is
// close-on-exec and never inherited by another child. EOF therefore represents
// parent death, even if the child has been reparented before it starts watching.
func ParentPipe(cmd *exec.Cmd) (parent, child *os.File, err error) {
	child, parent, err = os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	fd := 3 + len(cmd.ExtraFiles)
	cmd.ExtraFiles = append(cmd.ExtraFiles, child)
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, ParentFDEnv+"="+strconv.Itoa(fd))
	return parent, child, nil
}
