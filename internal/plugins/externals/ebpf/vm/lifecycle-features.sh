#!/bin/bash
# Unless explicitly stated otherwise all files in this repository are licensed
# under the MIT License.
# This product includes software developed at Guance Cloud (https://www.guance.com/).
# Copyright 2021-present Guance, Inc.

# Run only in the disposable lifecycle VM, with its DataKit API already ready.
set -euo pipefail
[ "${DK_EBPF_NATIVE_COLLECTORS:-}" = 1 ] || { echo 'Disposable VM opt-in required'; exit 1; }
export OPENSSL_CONF=/dev/null
child=0 ssl=0 gofixture=0 bash_mounted=0
cleanup() {
    for pid in "$child" "$ssl" "$gofixture"; do
        if [ "$pid" -gt 0 ]; then kill -KILL "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
    done
    if [ "$bash_mounted" -eq 1 ]; then umount /bin/bash; fi
    umount /sys/bus/event_source/devices/uprobe
    umount /sys/bus/event_source/devices/kprobe
}
trap cleanup EXIT
trap 'echo "FEATURE_ASSERT_FAILED line=$LINENO events=$(count)"; tail -n 25 /tmp/feature-partial-failure.out; tail -n 25 /var/log/datakit/feature-partial-failure.log' ERR
mkdir -p /tmp/no-probe-pmu
mount --bind /tmp/no-probe-pmu /sys/bus/event_source/devices/kprobe
mount --bind /tmp/no-probe-pmu /sys/bus/event_source/devices/uprobe
count() { cat /sys/kernel/tracing/kprobe_events /sys/kernel/tracing/uprobe_events | wc -l; }
[ "$(count)" -eq 0 ]
/usr/bin/openssl s_server -accept 127.0.0.1:18443 -cert /tls.crt -key /tls.key -www >/tmp/lifecycle-openssl.out 2>&1 &
ssl=$!
mkfifo /tmp/lifecycle-go-input
exec 9<>/tmp/lifecycle-go-input
/goid-fixture -mode=bench -loops=128 -workers=4 -hold <&9 >/tmp/lifecycle-go.out 2>&1 &
gofixture=$!
start() {
    local phase=$1
    /datakit-ebpf run --datakit-apiserver 127.0.0.1:9529 --hostname lifecycle-features \
        --enabled ebpf-net,ebpf-bash,ebpf-trace --l7net-enabled httpflow,httpflow-tls \
        --trace-uprobe --trace-allprocess --trace-server http://127.0.0.1:9529 \
        --pprof-host 127.0.0.1 --pprof-port 6061 --log "/var/log/datakit/$phase.log" \
        --log-level debug >"/tmp/$phase.out" 2>&1 &
    child=$!
}
ready() {
    local phase=$1
    for attempt in $(seq 1 150); do
        if ! kill -0 "$child" 2>/dev/null; then tail -n 30 "/tmp/$phase.out"; tail -n 30 "/var/log/datakit/$phase.log"; return 1; fi
        if grep -q '/SSL_read ' /sys/kernel/tracing/uprobe_events &&
            grep -q '/BIO_new_socket ' /sys/kernel/tracing/uprobe_events &&
            grep -q '/readline ' /sys/kernel/tracing/uprobe_events &&
            grep -q 'api tracer starting' "/var/log/datakit/$phase.log" 2>/dev/null; then
            echo "FEATURES_READY phase=$phase events=$(count)"
            return
        fi
        sleep 0.1
    done
    echo FEATURE_START_TIMEOUT; tail -n 30 "/var/log/datakit/$phase.log"; return 1
}
start feature-first
ready feature-first
active=$(count)
echo run >&9
printf 'GET / HTTP/1.0\r\n\r\n' | /usr/bin/openssl s_client -connect 127.0.0.1:18443 -quiet >/tmp/lifecycle-tls-response 2>/tmp/lifecycle-tls-client.err
grep -q 'HTTP/1.0 200' /tmp/lifecycle-tls-response
kill -KILL "$child"
wait "$child" 2>/dev/null || true
child=0
[ "$(count)" -eq "$active" ]
start feature-restart
ready feature-restart
[ "$(count)" -eq "$active" ]
kill -TERM "$child"
for attempt in $(seq 1 150); do [ ! -d "/proc/$child" ] && break; sleep 0.1; done
if kill -0 "$child" 2>/dev/null; then echo FEATURE_STOP_TIMEOUT; exit 1; fi
wait "$child"
child=0
[ "$(count)" -eq 0 ]
echo "FULL_FEATURE_RESTART_PASS active=$active remaining=0"

# Fail the final Bash acquisition after HTTP/TLS/network have already started.
# busybox has no readline symbol; the already-running shell remains unaffected.
mount --bind /bin/busybox /bin/bash
bash_mounted=1
start feature-partial-failure
for attempt in $(seq 1 150); do [ ! -d "/proc/$child" ] && break; sleep 0.1; done
if kill -0 "$child" 2>/dev/null; then echo FEATURE_ROLLBACK_TIMEOUT; exit 1; fi
if wait "$child"; then echo FEATURE_FALSE_START_SUCCESS; exit 1; fi
child=0
grep -q 'api tracer starting' /var/log/datakit/feature-partial-failure.log
grep -q 'run bash tracer' /tmp/feature-partial-failure.out /var/log/datakit/feature-partial-failure.log
[ "$(count)" -eq 0 ]
echo FULL_FEATURE_PARTIAL_START_ROLLBACK_PASS
