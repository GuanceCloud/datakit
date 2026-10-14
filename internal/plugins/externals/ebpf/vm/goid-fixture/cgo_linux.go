//go:build linux && cgo

package main

/*
#include <unistd.h>
static int fixture_c_write(void) {
 char value=1;
 return write(4,&value,1)==1;
}
*/
import "C"

func writeCGO() bool { return C.fixture_c_write() != 0 }
