// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package procwatch

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func referenceProcStatIdentity(pid int, data []byte) (string, int, uint64, error) {
	if len(data) == 0 {
		return "", 0, 0, fmt.Errorf("empty stat for pid %d", pid)
	}
	line := string(bytes.TrimSpace(data))
	start, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if start < 0 || end <= start {
		return "", 0, 0, fmt.Errorf("invalid stat format for pid %d", pid)
	}
	rest := strings.Fields(line[end+1:])
	if len(rest) < 20 {
		return "", 0, 0, fmt.Errorf("invalid stat field count for pid %d", pid)
	}
	parent, err := strconv.Atoi(rest[1])
	if err != nil {
		return "", 0, 0, err
	}
	born, err := strconv.ParseUint(rest[19], 10, 64)
	if err != nil {
		return "", 0, 0, err
	}
	return line[start+1 : end], parent, born, nil
}

func identityStatFixture(name, parent, start string, separator string) []byte {
	fields := strings.Fields("S 1 1 0 -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 12345 0 0 0 0")
	fields[1], fields[19] = parent, start
	return []byte("42 (" + name + ")" + separator + strings.Join(fields, separator) + "\n")
}

func FuzzProcStatIdentity(f *testing.F) {
	for _, data := range [][]byte{
		nil, []byte("42 (broken) S 1"),
		identityStatFixture("worker", "1", "12345", " "),
		identityStatFixture("worker (stage) )\nnext", "-1", "18446744073709551615", "	"),
		identityStatFixture("工作 🧵", "2", "0", " "),
		identityStatFixture("bad-parent", "9223372036854775808", "1", " "),
		identityStatFixture("bad-start", "1", "18446744073709551616", " "),
	} {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxProcessStatReadBytes+1 {
			return
		}
		want, parent, start, werr := referenceProcStatIdentity(42, data)
		got, gparent, gstart, gerr := parseProcessStatData(42, data)
		if (gerr == nil) != (werr == nil) || (gerr != nil && gerr.Error() != werr.Error()) {
			t.Fatalf("error changed: got=%v want=%v", gerr, werr)
		}
		if got != want || gparent != parent || gstart != start {
			t.Fatal("process identity differs from original parser")
		}
	})
}

func TestProcStatNameOwnsOnlyItsBytes(t *testing.T) {
	data := identityStatFixture("worker", "1", "12345", " ")
	name, parent, start, err := parseProcessStatData(42, data)
	if err != nil || name != "worker" || parent != 1 || start != 12345 {
		t.Fatal("fixture parse failed", err)
	}
	for i := range data {
		data[i] = 'x'
	}
	if name != "worker" {
		t.Fatal("process name aliases reusable stat bytes")
	}
}
