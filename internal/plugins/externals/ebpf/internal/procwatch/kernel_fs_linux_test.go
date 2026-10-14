//go:build linux

package procwatch

import (
	"os"
	"runtime"
	"testing"
)

func TestNativeReadOnlyAMD64FSCalibration(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_FS") != "1" || runtime.GOARCH != "amd64" {
		t.Skip("explicit native FS calibration")
	}
	offset, err := inferAMD64TaskFSBase()
	if err != nil || offset <= 0 || offset >= 16384 {
		t.Fatal(offset, err)
	}
	t.Log("two original FS bases validated against task offset", offset)
}
