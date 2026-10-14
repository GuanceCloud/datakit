//go:build linux

package procwatch

import (
	"os"
	"testing"
)

func TestNativeI386TaskTLSCalibration(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_TLS_CALIBRATION") != "1" {
		t.Skip("explicit isolated native TLS calibration")
	}
	offset, err := inferI386TaskTLS()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("task TLS array offset", offset)
}
