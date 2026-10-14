.PHONY: all clean cleancache bindata bpfobjs build build-go

# clang failures must not be hidden by a successful llc at the end of a pipe.
SHELL := /bin/bash
.SHELLFLAGS := -e -o pipefail -c

GO ?= go
GOTOOLCHAIN ?= local
export GOTOOLCHAIN

GOOS ?= linux
GOARCH ?=

ARCH ?= $(shell uname -m | sed -e s/x86_64/x86_64/ \
				  -e s/aarch64.\*/arm64/)

MACHINE_ARCH := $(ARCH)
GO_ARCH := $(MACHINE_ARCH)

# BPF's LLVM data layout remains 64-bit, including on a 32-bit kernel.

ifeq ($(MACHINE_ARCH),x86_64)
        MACHINE_ARCH := x86
		GO_ARCH := amd64
endif
ifeq ($(MACHINE_ARCH),amd64)
        MACHINE_ARCH := x86
		GO_ARCH := amd64
endif

ifneq ($(filter $(GO_ARCH),i386 i486 i586 i686),)
	GO_ARCH := 386
endif

ifneq ($(GOARCH),)
	GO_ARCH := $(GOARCH)
endif

ifeq ($(GO_ARCH),amd64)
	MACHINE_ARCH := x86
	CLANG_TARGET ?= x86_64-linux-gnu
endif

ifeq ($(GO_ARCH),arm64)
	MACHINE_ARCH := arm64
	CLANG_TARGET ?= aarch64-linux-gnu
endif

ifeq ($(GO_ARCH),386)
	MACHINE_ARCH := x86
	CLANG_TARGET ?= x86_64-linux-gnu
	BPF_ABI_TAGS := -DDK_KERNEL_32BIT=1
endif

DKE_ARCH    := $(GOOS)/$(GO_ARCH)
DKE_VERSION := $(shell sh -c 'command -v git >/dev/null 2>&1 && git describe --tags || echo unknown')
DKE_COMMIT  := $(shell sh -c 'command -v git >/dev/null 2>&1 && git rev-parse --short HEAD || echo unknown')
DKE_DATE    := $(shell date -u +'%Y-%m-%dT%H:%M:%SZ')

ARGS ?=
GO_BUILD_TAGS ?= ebpf netgo
CGO_ENABLED ?= 0

SRCPATH ?= .
SRC_PATH := $(SRCPATH)

INTERNAL_PATH := $(SRC_PATH)/internal

EBPF_BIN_PATH := $(INTERNAL_PATH)/c/elf/linux_$(GO_ARCH)

OUTPATH ?= $(SRC_PATH)/dist/$(GO_ARCH)/
OUT_PATH := $(OUTPATH)

$(shell mkdir -p $(EBPF_BIN_PATH))

DK_BPF_KERNEL_SRC_PATH ?= /usr/src/linux-headers-$(shell uname -r)
DK_BPF_KERNEL_COMMON_SRC_PATH ?= $(DK_BPF_KERNEL_SRC_PATH)

KERNEL_UAPI_INCLUDE := -isystem$(DK_BPF_KERNEL_COMMON_SRC_PATH)/arch/$(MACHINE_ARCH)/include/uapi \
		-isystem$(DK_BPF_KERNEL_SRC_PATH)/arch/$(MACHINE_ARCH)/include/generated/uapi \
		-isystem$(DK_BPF_KERNEL_COMMON_SRC_PATH)/include/uapi \
		-isystem$(DK_BPF_KERNEL_SRC_PATH)/include/generated/uapi

KERNEL_INCLUDE := -isystem$(DK_BPF_KERNEL_COMMON_SRC_PATH)/arch/$(MACHINE_ARCH)/include \
		-isystem$(DK_BPF_KERNEL_SRC_PATH)/arch/$(MACHINE_ARCH)/include/generated \
		-isystem$(DK_BPF_KERNEL_COMMON_SRC_PATH)/include \
		-isystem$(DK_BPF_KERNEL_SRC_PATH)/include \
		$(KERNEL_UAPI_INCLUDE)

BPF_INCLUDE := $(KERNEL_INCLUDE) \
		-include linux/kconfig.h \
		-I$(INTERNAL_PATH)/c/common \
		-include asm_goto_workaround.h

BUILD_TAGS := -D__KERNEL__ -D__BPF_TRACING__ \
		$(BPF_ABI_TAGS) \
		$(if $(CLANG_TARGET),--target=$(CLANG_TARGET)) \
		$(ARGS) \
		-fno-stack-protector -g \
		-Wno-unused-value \
		-Wno-pointer-sign \
		-Wno-compare-distinct-pointer-types \
		-Wno-gnu-variable-sized-type-not-at-end \
		-Wno-address-of-packed-member \
		-Wno-tautological-compare\
		-Wno-unknown-warning-option \
		-O2 -emit-llvm

all: build

cleancache:
	$(GO) clean -cache gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf

apiflow.o: 
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/apiflow/apiflow.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/apiflow.o

apiflow_legacy.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DDK_LEGACY_CONST_IMM -DDK_DISABLE_LRU_HASH \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/apiflow/apiflow.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/apiflow_legacy.o

netflow.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/netflow/netflow.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/netflow.o

netflow_legacy.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DDK_LEGACY_CONST_IMM -DDK_DISABLE_LRU_HASH \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/netflow/netflow.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/netflow_legacy.o

process_sched.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/process_sched/process_sched.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/process_sched.o

conntrack.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/conntrack/conntrack.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/conntrack.o

conntrack_legacy.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DDK_LEGACY_CONST_IMM -DDK_DISABLE_LRU_HASH \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/conntrack/conntrack.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/conntrack_legacy.o

offset_guess.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_guess.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_guess.o

offset_guess_legacy.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DDK_DISABLE_LRU_HASH \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_guess.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_guess_legacy.o

offset_httpflow.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_httpflow.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_httpflow.o

offset_httpflow_legacy.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DDK_LEGACY_CONST_IMM -DDK_DISABLE_LRU_HASH \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_httpflow.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_httpflow_legacy.o

offset_conntrack.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_conntrack.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_conntrack.o

offset_tcp_seq.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_tcp_seq.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_tcp_seq.o

offset_tcp_seq_legacy.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DDK_LEGACY_CONST_IMM -DDK_DISABLE_LRU_HASH \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/offset_guess/offset_tcp_seq.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/offset_tcp_seq_legacy.o

host_peer_filter.o:
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-DKBUILD_MODNAME=\"datatkit-ebpf\" \
		-c $(INTERNAL_PATH)/c/l4log/host_peer_filter.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/host_peer_filter.o

bash_history.o: 
	clang $(BPF_INCLUDE) $(BUILD_TAGS) \
		-c $(INTERNAL_PATH)/c/bash_history/bash_history.c \
		-o - | llc -march=bpf -filetype=obj -o $(EBPF_BIN_PATH)/bash_history.o

bindata: offset_guess.o offset_guess_legacy.o offset_httpflow.o offset_httpflow_legacy.o offset_conntrack.o offset_tcp_seq.o offset_tcp_seq_legacy.o \
			host_peer_filter.o \
			netflow.o netflow_legacy.o apiflow.o apiflow_legacy.o bash_history.o conntrack.o conntrack_legacy.o process_sched.o
	llvm-strip $(EBPF_BIN_PATH)/*.o --strip-debug

bpfobjs: bindata

build: bpfobjs build-go

build-go:
	GO111MODULE=on CGO_ENABLED=$(CGO_ENABLED) GOOS=$(GOOS) GOARCH=$(GO_ARCH) \
	$(GO) build -tags="$(GO_BUILD_TAGS)" -ldflags "-w -s \
		-X 'main.Arch=${DKE_ARCH}' \
        -X 'main.Date=${DKE_DATE}'" -o $(OUT_PATH) $(SRC_PATH)/cmd/datakit-ebpf/datakit-ebpf.go

clean:
	rm -r $(OUT_PATH)
	rm -r $(EBPF_BIN_PATH)
