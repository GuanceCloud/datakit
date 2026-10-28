#!/usr/bin/env python3
# Unless explicitly stated otherwise all files in this repository are licensed
# under the MIT License.
# This product includes software developed at Guance Cloud (https://www.guance.com/).
# Copyright 2021-present Guance, Inc.

"""Boot an actual i386 kernel and check uploaded points, including exact counters.

The test owns an initramfs and a QEMU process. It never attaches probes to the host.
All inputs are explicit; the serial log and initramfs remain in the output folder.
"""

import argparse
import gzip
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import uuid


def run(argv, **kwargs):
    return subprocess.run(argv, check=True, **kwargs)


def strip_live_progress(serial):
    # Live tails repeat fixture markers. Keep raw logs, but count only the
    # final fixture transcript when validating workload completion/totals.
    return re.sub(r"\n?FIXTURE_PROGRESS_BEGIN\n.*?FIXTURE_PROGRESS_END\n?", "\n", serial, flags=re.S)


def nat_service_matches(tags, port, backend):
    if tags.get("dst_port") == port:
        return True
    # Unknown roles retain their NAT endpoint and namespace, without a guessed
    # service port. Exact bytes and translated endpoints are checked below.
    return (tags.get("direction") == "unknown" and
            tags.get("src_port") == "*" and tags.get("dst_port") == "*" and
            tags.get("dst_nat_port") == backend)


def validate(serial, nat, connections=20, retrans=False, stall=0, fail_uploads=0, pressure=False, arch="386", l7=False, api_state_pressure=False, cpu_hotplug=False, tls=True, zero_copy_rounds=1):
    serial = strip_live_progress(serial)
    if "VM_DONE" not in serial or "FIXTURE_TRAFFIC_DONE" not in serial:
        raise ValueError("guest/traffic did not finish; inspect serial.log")
    if "BPF_CHECK_DONE" not in serial:
        raise ValueError("compiled BPF objects were not verified")
    errors = ["FIXTURE_FAILED", "BPF_CHECK_FAILED", "verification failed", "unaligned 64-bit atomic",
              "start netflow runtime:", "resolve requested httpflow", "start requested httpflow", "kernel offset guess exhausted", "COLLECTOR_SHUTDOWN_TIMEOUT", "DEBUG_FETCH_FAILED", "METRICS_FETCH_FAILED", "panic:",
              "soft lockup", "hard LOCKUP", "Kernel panic"]
    if nat:
        errors += ["skip conntrack", "continue without conntrack", "unknown symbol in module"]
    for error in errors:
        if error in serial:
            raise ValueError(f"guest error: {error}; inspect serial.log")
    if not re.search(r"Linux .* " + (r"i[3-6]86" if arch == "386" else "x86_64") + r" GNU/Linux", serial):
        raise ValueError("test did not boot the selected native kernel")
    offset = json.loads(serial.split("OFFSETS_BEGIN\n", 1)[1].split("VM_DONE", 1)[0].strip())
    if offset["meta"]["arch"] != arch:
        raise ValueError("cache has incorrect architecture")
    uploads = serial.split("UPLOADS_BEGIN\n", 1)[1].split("OFFSETS_BEGIN", 1)[0]
    result = {}
    points = []
    http_points = []
    monitor = []
    for line in uploads.splitlines():
        if not line.startswith("{"):
            continue
        for lp in json.loads(line)["body"].splitlines():
            if lp.startswith(("netflow,", "httpflow,")):
                tags, fields, _ = re.split(r"(?<!\\) ", lp, maxsplit=2)
                tag_map = dict(re.findall(r",([a-z_]+)=([^,]+)", tags))
                # A lookahead avoids consuming the separator before the next field.
                field_map = {k: float(v) for k, v in re.findall(
                    r"(?:^|,)([a-z_]+)=(-?[0-9.]+)(?:i|u)?(?=,|$)", fields)}
                if lp.startswith("netflow,"):
                    points.append((tag_map, field_map))
                else:
                    path = re.search(r'(?:^|,)path="([^"\\]*)"', fields)
                    http_points.append((tag_map, field_map, path[1] if path else ""))
            if lp.startswith("ebpf_monitor,"):
                sample = {}
                for field in ["perf_lost_total", "perf_read_errors", "sender_errors", "tpacket_drops"]:
                    match = re.search(rf"(?: |,){field}=(\d+)i(?:,| )", lp)
                    if not match:
                        raise ValueError(f"monitor is missing {field}")
                    sample[field] = int(match.group(1))
                    if sample[field] != 0 and not (field == "perf_lost_total" and (stall or cpu_hotplug) or field == "sender_errors" and fail_uploads):
                        raise ValueError(f"nonzero {field}: {match.group(1)}")
                for field in ["rss_bytes", "heap_alloc_bytes"]:
                    match = re.search(rf"(?: |,){field}=(\d+)i(?:,| )", lp)
                    if not match:
                        raise ValueError(f"monitor is missing {field}")
                    sample[field] = int(match.group(1))
                message = re.search(r'message=("(?:\\.|[^"\\])*")', lp)
                if not message:
                    raise ValueError("monitor is missing structured state")
                state = json.loads(json.loads(message[1]))
                entries = state["cache"]["entries"]
                for name, count in entries.items():
                    if ("/update_fail_" in name or "/evidence_update_fail_" in name or name.endswith("tuple_update_fail_total")) and count and not (pressure and name.endswith("update_fail_flow_admission") or (stall or cpu_hotplug) and name.endswith("update_fail_notification")):
                        raise ValueError(f"BPF map updates failed: {name}={count}")
                sample["flow_admission_failures"] = entries.get("netflow/update_fail_flow_admission", 0)
                sample["closed_event_queue"] = entries.get("netflow/closed_event_queue", 0)
                ratio = state["bpf"]["fill_ratio"].get("netflow/bpfmap_flows")
                if ratio is not None:
                    # The fixture uses the default 65536-entry maps. Remaining
                    # uploader connections must not hide thousands of orphaned
                    # states from tcp_close/late CLOSE_WAIT races.
                    sample["tcp_stats_entries"] = round(ratio * (1024 if pressure else 65536))
                monitor.append(sample)
    if "FAST_OPEN_CASE_OK" in serial:
        samples=[f for t,f in points if t.get("transport")=="tcp" and t.get("dst_port")=="40018"]
        totals=tuple(sum(f.get(k,0) for f in samples) for k in ["bytes_written","tcp_connect_attempts","tcp_connect_failures","tcp_established"])
        if totals!=(18,1,1,0):
            raise ValueError(f"Fast Open data was confused with an established handshake: {totals}")
    followup = re.search(r"NAT_CROSS_DONE netns=net:\[(\d+)\]",serial)
    if followup:
        # Client ports are intentionally rolled up. The two UDP fixtures share
        # the same aggregate, so preserve their combined byte/NAT requirement.
        for ns,port,protocol,backend,size in [(followup[1],"19091","tcp","18289",64),(followup[1],"19091","udp","18389",352),(None,"19088","tcp","18288",32)]:
            selected=[(t,f) for t,f in points if nat_service_matches(t, port, backend) and t.get("transport")==protocol and (ns is None or t.get("netns")==ns)]
            if not selected or any(t.get("dst_nat_ip")!="10.23.0.1" or t.get("dst_nat_port")!=backend for t,f in selected if f.get("bytes_written",0) or f.get("bytes_read",0)):
                raise ValueError(f"NAT followup {port}/{protocol}: endpoint missing or incorrect")
            for field in ["bytes_written","bytes_read"]:
                if sum(f.get(field,0) for _,f in selected)!=size: raise ValueError(f"NAT followup {port}/{protocol}: inaccurate {field}")
        result["nat_followup"]={"preexisting_tcp_bytes_per_direction":32,"veth_tcp_bytes_per_direction":64,"veth_udp_bytes_per_direction":32,"rapid_udp_reuse_sockets":20,"rapid_udp_reuse_bytes_per_direction":320}
    namespace = re.search(r"NETNS_LINK=net:\[(\d+)\]", serial)
    identities = re.findall(r"NAT_IDENTITY_CASE index=(\d+) netns=net:\[(\d+)\] tcp_backend=(\d+) udp_backend=(\d+)",serial)
    allowed_namespaces = {int(namespace[1]) % (1 << 32)} if namespace else set()
    allowed_namespaces.update(int(ns) for _,ns,_,_ in identities)
    cross = re.search(r"NAT_CROSS_DONE netns=net:\[(\d+)\]",serial)
    if cross: allowed_namespaces.add(int(cross[1]))
    if namespace and any(int(t.get("netns", 0)) not in allowed_namespaces for t,_ in points):
        raise ValueError("netflow namespace does not match the kernel namespace identifier")
    for index, ns, tcp_backend, udp_backend in identities:
        for protocol, backend, size in [("tcp",tcp_backend,32),("udp",udp_backend,16)]:
            selected=[(t,f) for t,f in points if t.get("netns")==ns and t.get("transport")==protocol and nat_service_matches(t, "19089", backend)]
            if not selected or any(t.get("dst_nat_ip")!="10.23.0.1" or t.get("dst_nat_port")!=backend for t,f in selected if f.get("bytes_written",0) or f.get("bytes_read",0)):
                raise ValueError(f"NAT identity namespace {ns} {protocol}: missing or crossed backend")
            if any(sum(f.get(field,0) for _,f in selected)!=size for field in ["bytes_written","bytes_read"]):
                raise ValueError(f"NAT identity namespace {ns} {protocol}: incorrect bytes")
    if not points:
        raise ValueError("no uploaded netflow points")
    if len(monitor) < 2:
        raise ValueError("expected at least two monitor collection intervals")
    if monitor[-1].get("tcp_stats_entries", 65536) > 16 or monitor[-1]["closed_event_queue"] != 0:
        raise ValueError("closed TCP state or events were not reclaimed")
    if "RELIABILITY_TRAFFIC_DONE" not in serial:
        raise ValueError("reliability workload did not finish")
    for family in ["IPv4", "IPv6"]:
        plain = [f for t, f in points if t.get("family") == family and t.get("transport") == "udp" and t.get("src_port") == "18084"]
        if sum(f.get("bytes_read", 0) for f in plain) != 84 or sum(f.get("packets_read", 0) for f in plain) != 12:
            raise ValueError(f"{family}: wildcard/plain UDP, MSG_PEEK or zero datagram accounting failed")
    for family in ["IPv4", "IPv6"]:
        for side, local, remote, metric, packets in [("client",None,"18086","written",2),("server","18086",None,"read",1)]:
            selected=[f for t,f in points if t.get("family")==family and t.get("transport")=="udp" and (t.get("src_port")==local if local else t.get("dst_port")==remote)]
            if sum(f.get("bytes_"+metric,0) for f in selected)!=7 or sum(f.get("packets_"+metric,0) for f in selected)!=packets:
                raise ValueError(f"{family} UDP cork {side} lost tuple/bytes or confused calls with datagrams")
    for port, size in [(40000, 64), (40002, 4096), (40004, 64)]:
        client = [f for t, f in points if t.get("dst_port") == str(port) and t.get("src_port") == "*" and t.get("conn_side") == "client"]
        server = [f for t, f in points if t.get("src_port") == str(port) and t.get("dst_port") == "*" and t.get("conn_side") == "server"]
        if sum(f.get("bytes_written", 0) for f in client) != size or sum(f.get("bytes_read", 0) for f in client) != 32 or sum(f.get("tcp_closed", 0) for f in client) != 1:
            raise ValueError(f"TCP port {port}: role, sendfile/shared-FD or MSG_PEEK accounting failed")
        if sum(f.get("bytes_read", 0) for f in server) != size or sum(f.get("tcp_closed", 0) for f in server) != 1:
            raise ValueError(f"TCP port {port}: accepted socket role or bytes failed")
    if "LATE_ACCEPT_HALF_CLOSE_DONE" in serial:
        for family in ["IPv4", "IPv6"]:
            for role in ["client", "server"]:
                selected = [f for t, f in points if t.get("family") == family and t.get("conn_side") == role and (t.get("src_port") if role == "server" else t.get("dst_port")) == "40034"]
                totals = {metric: sum(f.get(metric, 0) for f in selected) for metric in ["bytes_read", "bytes_written", "tcp_established", "tcp_closed"]}
                if totals != {"bytes_read": 64, "bytes_written": 64, "tcp_established": 8, "tcp_closed": 8}:
                    raise ValueError(f"late accept {family} {role}: {totals}")
        result["late_accept_half_close"] = {"connections_per_family": 8, "bytes_per_direction_per_family": 64}
    if fail_uploads:
        hashes = re.findall(r"UPLOAD_REJECTED sha256=(\w+)",serial)
        replay = re.findall(r"UPLOAD_REPLAYED sha256=(\w+)",serial)
        if len(hashes) != fail_uploads or len(set(hashes)) != 1 or replay != [hashes[0]]:
            raise ValueError("outbox retry/restart did not preserve exact payload")
    # Map admission pressure and notification loss are distinct injections.
    if stall and not pressure and not any(m["perf_lost_total"] > 0 for m in monitor):
        raise ValueError("notification-loss test did not overflow perf buffer")
    if pressure:
        if "PRESSURE_RECOVERY_DONE" not in serial or not any(m["flow_admission_failures"] > 0 for m in monitor):
            raise ValueError("map pressure was not exposed")
        fresh = [f for t,f in points if t.get("dst_port") == "40008" and t.get("conn_side") == "client"]
        if sum(f.get("tcp_established",0) for f in fresh) != 20 or sum(f.get("bytes_written",0) for f in fresh) != 160:
            raise ValueError("admission did not recover after map pressure")
    wide=re.search(r"WIDE_COUNTER_DONE bytes=(\d+)",serial)
    if wide:
        expected=int(wide[1])
        for side,local,remote,metric in [("client",None,"40018","written"),("server","40018",None,"read")]:
            rows=[f for t,f in points if t.get("transport")=="tcp" and t.get("conn_side")==side and (t.get("src_port")==local if local else t.get("dst_port")==remote)]
            if sum(f.get("bytes_"+metric,0) for f in rows)!=expected:
                raise ValueError(f"{side} 64-bit counter tore, wrapped or replayed")
    evidence = {}
    for port, payload in re.findall(r"^TCP_DIAGNOSTICS port=(\d+) (.+)$", serial, re.MULTILINE):
        evidence[int(port)] = json.loads(payload)
    if "TCP_DIAGNOSTIC_TRAFFIC_DONE" not in serial:
        raise ValueError("TCP diagnostic workload did not finish")
    def tcp_rows(port, role):
        return [r["tcp"] for r in evidence[port]["connections"] if r["role"] == role]
    if not any(r["active_reset_calls"] == 1 for r in tcp_rows(40010, "client")) or not any(r["received_resets"] == 1 for r in tcp_rows(40010, "server")):
        raise ValueError("active/received resets were not attributed to the correct socket")
    if not any(r.get("close_wait_duration_ns", 0) >= 900_000_000 for r in tcp_rows(40012, "server")):
        raise ValueError("CLOSE_WAIT duration was not observed")
    if not any(r["probe0_calls"] > 0 for r in tcp_rows(40016, "client")):
        raise ValueError("blocked receiver did not produce window-probe evidence")
    if any(r.get("connect_duration_ns", 0) for e in evidence.values() for r in e["connections"] if r["role"] == "server"):
        raise ValueError("accept time was incorrectly reported as handshake duration")
    if not any(r.get("connect_duration_ns", 0) > 0 for r in tcp_rows(40010, "client")):
        raise ValueError("active connect duration was not observed")
    if retrans and not any(r["rto_timer_fires"] > 0 for r in tcp_rows(18083, "client")):
        raise ValueError("dropped SYN did not produce RTO evidence")
    soak = re.search(r"SOAK_DONE seconds=(\d+) concurrency=(\d+) connections=(\d+) bytes=(\d+)", serial)
    soak_nat = "SOAK_NAT backend=40014 destination=40015" in serial
    if soak:
        count, expected_bytes = int(soak[3]), int(soak[4])
        for role in ["client", "server"]:
            flows = [f for t,f in points if t.get("conn_side") == role and (t.get("dst_port") if role == "client" else t.get("src_port")) == ("40015" if soak_nat and role == "client" else "40014")]
            if soak_nat and role == "client" and any(t.get("dst_nat_ip") != "10.23.0.1" or t.get("dst_nat_port") != "40014" for t,f in points if t.get("dst_port") == "40015" and (f.get("bytes_written",0) or f.get("bytes_read",0))):
                raise ValueError("sustained DNAT endpoint missing or crossed")
            if any(sum(f.get(metric,0) for f in flows) != expected for metric,expected in [("bytes_read",expected_bytes),("bytes_written",expected_bytes),("tcp_established",count),("tcp_closed",count)]):
                raise ValueError(f"sustained {role}: bytes or connections were lost/replayed")
    if "DIAGNOSTICS_BEGIN\n" in serial:
        diagnostics = json.loads(serial.split("DIAGNOSTICS_BEGIN\n",1)[1].split("UPLOADS_BEGIN",1)[0].strip())
        health = diagnostics["health"]
        if not health.get("tcp_lifecycle_source") or not all(health["tcp_hooks"].get(k) for k in ["state_changes", "socket_destroy"]):
            raise ValueError("TCP lifecycle coverage is unavailable or not explained")
        if health.get("tcp_lifecycle_read_errors", 0) or not stall and health.get("tcp_lifecycle_lost", 0):
            raise ValueError("unexpected native TCP lifecycle read/loss error")
        if not diagnostics["health"]["kprobe_profile_available"]:
            raise ValueError("kprobe loss profile unavailable on tracefs test guest")
        if diagnostics["health"]["maps"].get("udp_cork",{}).get("entries",0)!=0:
            raise ValueError("closed IPv6 cork state was not reclaimed")
        misses = {k:v for k,v in health.get("kprobe_misses",{}).items() if v}
        if misses:
            # sk_destruct is an entry probe shared by every socket family.
            # Old kernels may miss a redundant cleanup entry while the native
            # TCP destroy stream and independent application totals stay exact.
            # Preserve the miss in acceptance evidence; never waive I/O probes.
            if set(misses) != {"sk_destruct"} or "tcp:tcp_destroy_sock" not in health.get("tcp_lifecycle_source","") or health.get("tcp_lifecycle_lost",0) or health.get("tcp_lifecycle_read_errors",0):
                raise ValueError("native workload missed required probes")
            if health.get("maps",{}).get("sockets",{}).get("entries",65536) > 16:
                raise ValueError("cleanup miss left an unbounded socket identity backlog")
            result["redundant_cleanup_kprobe_misses"] = misses
        if diagnostics["pending_bytes"] > diagnostics["pending_limit_bytes"] or diagnostics["pending_batches"] > diagnostics["pending_limit_batches"]:
            raise ValueError("memory output queue exceeded its limits")
        if any(diagnostics["output_drops"].values()):
            raise ValueError("unexpected discarded output")
        if not any(f["destination"]=="10.44.0.1" and f["port"]==18087 and f["errno"]<0 for e in [diagnostics]+list(evidence.values()) for f in (e["network_evidence"]["connect_failures"] or [])):
            raise ValueError("pre-route connect failure lost destination/errno")
        if diagnostics.get("error"):
            raise ValueError("diagnostic collector error")
    if "LATE_ATTACH_READY" in serial:
        match = re.search(r"LATE_ATTACH_DONE client_in=(\d+) client_out=(\d+) server_in=(\d+) server_out=(\d+)", serial)
        if not match:
            raise ValueError("late attachment workload did not finish")
        for side, local, remote, start in [("client", "30010", "10010", 1), ("server", "10010", "30010", 3)]:
            selected = [f for t, f in points if t.get("src_port") in [local, "*"] and t.get("dst_port") == remote]
            if sum(f.get("bytes_written", 0) for f in selected) != 640 or sum(f.get("bytes_read", 0) for f in selected) != 640:
                raise ValueError(f"{side}: pre-attachment bytes replayed or new bytes lost")
            for field, group in [("packets_read", start), ("packets_written", start+1)]:
                actual = sum(f.get(field, 0) for f in selected)
                expected = int(match[group])
                # Final FIN/ACK packets can arrive after TCP_INFO is sampled.
                if not max(1,expected-2) <= actual <= expected+4:
                    raise ValueError(f"{side}: pre-attachment segment counters replayed: {field}={actual}, new TCP_INFO delta={expected}")
    for family in ["IPv4", "IPv6"]:
        udp = [(t, f) for t, f in points if t.get("family") == family and
               t.get("transport") == "udp" and t.get("dst_port") == "18081" and
               t.get("direction") == "outgoing"]
        totals = {field: sum(f.get(field, 0) for _, f in udp) for field in
                  ["bytes_written", "bytes_read", "packets_written", "packets_read"]}
        expected = dict(bytes_written=800, bytes_read=800, packets_written=100, packets_read=100)
        if totals != expected:
            raise ValueError(f"{family} UDP counters {totals}, expected {expected}")
        server = [(t, f) for t, f in points if t.get("family") == family and
                  t.get("transport") == "udp" and t.get("src_port") == "18081" and
                  t.get("direction") == "incoming"]
        server_totals = {field: sum(f.get(field, 0) for _, f in server) for field in expected}
        if server_totals != expected:
            raise ValueError(f"{family} UDP server counters {server_totals}, expected {expected}")
        tcp = [(t, f) for t, f in points if t.get("family") == family and
               t.get("transport") == "tcp" and t.get("dst_port") == "18080" and
               t.get("direction") == "outgoing"]
        if sum(f.get("tcp_established", 0) for _, f in tcp) != connections:
            raise ValueError(f"{family}: short TCP connections were lost or counted twice")
        for field, expected in [("bytes_written", connections * 115), ("bytes_read", connections * 146),
                                ("tcp_connect_attempts", connections), ("tcp_closed", connections),
                                ("tcp_connect_failures", 0)]:
            actual = sum(f.get(field, 0) for _, f in tcp)
            if actual != expected:
                raise ValueError(f"{family} TCP {field}={actual}, expected {expected}")
        server_tcp = [(t, f) for t, f in points if t.get("family") == family and
                      t.get("transport") == "tcp" and t.get("src_port") == "18080" and
                      t.get("direction") == "incoming"]
        server_groups = [("direct", [f for t, f in server_tcp if t.get("dst_ip") != "10.23.0.2"])]
        if nat and family == "IPv4":
            server_groups.append(("DNAT", [f for t, f in server_tcp if t.get("dst_ip") == "10.23.0.2"]))
        expected_server_connections = connections * len(server_groups)
        for label, rows in server_groups:
            for field, expected in [("tcp_established", connections), ("tcp_closed", connections),
                                    ("tcp_connect_failures", 0), ("bytes_read", connections * 115),
                                    ("bytes_written", connections * 146)]:
                actual = sum(f.get(field, 0) for f in rows)
                if actual != expected:
                    raise ValueError(f"{family} {label} incoming TCP {field}={actual}, expected {expected}")
        if not any(f.get("rtt", 0) > 0 and f.get("packets_written", 0) > 0 and
                   t.get("process_name") == "fixture" and t.get("netns") not in [None, "0"]
                   for t, f in tcp):
            raise ValueError(f"{family}: missing RTT, packet counts, process or namespace")
        result[family] = dict(udp=totals, udp_server=server_totals, tcp_connections=connections,
                             tcp_bytes_written=connections * 115, tcp_bytes_read=connections * 146,
                             tcp_attempts=connections, tcp_closed=connections,
                             tcp_server_connections=expected_server_connections)
    if not any(t.get("dst_domain", "").rstrip(".") == "i386.example.test" for t, _ in points):
        raise ValueError("DNS response was not associated with the destination")
    failures = [f for t, f in points if t.get("dst_port") == "18082" and t.get("transport") == "tcp" and t.get("direction") == "outgoing" and t.get("dst_ip") == "10.23.0.1"]
    if (sum(f.get("tcp_connect_failures", 0) for f in failures) != 1 or
        sum(f.get("tcp_connect_attempts", 0) for f in failures) != 1 or
        sum(f.get("tcp_established", 0) for f in failures) != 0):
        raise ValueError("refused connection was missing or counted as established")
    if retrans:
        timed_out = [f for t, f in points if t.get("dst_port") == "18083" and t.get("transport") == "tcp" and t.get("direction") == "outgoing" and t.get("dst_ip") == "10.23.0.1"]
        if sum(f.get("retransmits", 0) for f in timed_out) < 1:
            raise ValueError("dropped SYN did not produce a retransmit")
        if (sum(f.get("tcp_connect_failures", 0) for f in timed_out) != 1 or
            sum(f.get("tcp_connect_attempts", 0) for f in timed_out) != 1 or
            sum(f.get("tcp_established", 0) for f in timed_out) != 0):
            raise ValueError("timed-out connection was not reported")
        result["dropped_syn"] = dict(attempts=1, failures=1, established=0,
                                     retransmits=sum(f.get("retransmits", 0) for f in timed_out))
    if nat and not any(t.get("dst_ip") == "10.23.0.2" and t.get("dst_nat_ip") == "10.23.0.1"
                       and t.get("dst_nat_port") == "18080" for t, _ in points):
        raise ValueError("DNAT destination was not reported")
    if nat:
        translated = [f for t, f in points if t.get("dst_port") == "19080" and
                      t.get("transport") == "tcp" and t.get("direction") == "outgoing" and t.get("dst_ip") == "10.23.0.2" and
                      t.get("dst_nat_ip") == "10.23.0.1" and t.get("dst_nat_port") == "18080"]
        if sum(f.get("tcp_established", 0) for f in translated) != connections:
            raise ValueError("some DNAT connections lost their destination association")
        if any(sum(f.get(field,0) for f in translated) != connections*size for field,size in [("bytes_written",115),("bytes_read",146)]):
            raise ValueError("some DNAT application bytes lost their destination association")
        result["dnat_connections"] = connections
    bpf = re.search(r"BPF_CHECK_DONE objects=(\d+) programs=(\d+)", serial)
    result["bpf"] = dict(objects=int(bpf[1]), programs=int(bpf[2]))
    result["tcp_diagnostics"] = evidence
    if "DIAGNOSTICS_BEGIN\n" in serial:
        result["tcp_lifecycle"] = {k: health[k] for k in ["tcp_lifecycle_source", "tcp_lifecycle_lost", "tcp_lifecycle_read_errors"]}
    if soak:
        result["soak"] = dict(seconds=int(soak[1]), concurrency=int(soak[2]), connections=int(soak[3]), bytes_per_direction=int(soak[4]), dnat=soak_nat)
    result["kernel"] = offset["meta"]["kernel_release"]
    result["dnat"] = nat
    if identities:
        result["dnat_identity"] = [dict(index=int(i),netns=int(ns),tcp_backend=int(tcp),udp_backend=int(udp),tcp_bytes_per_direction=32,udp_bytes_per_direction=16) for i,ns,tcp,udp in identities]
    result["retransmits"] = retrans
    result["refused"] = dict(attempts=1, failures=1, established=0)
    result["monitor"] = monitor
    if l7:
        if "L7_FIXTURE_DONE" not in serial or "HTTP flow offsets" not in serial and "HTTP flow offsets from BTF" not in serial:
            raise ValueError("native L7 runtime/fixture did not finish")
        # Aggregated rows must be checked by count, not by the number of rows.
        if not (stall or api_state_pressure):
            for family in ["IPv4", "IPv6"]:
                for side in ["client", "server"]:
                    rows=[f for t,f,path in http_points if t.get("server_port")=="18080" and t.get("family")==family and t.get("conn_side")==side and path=="/"]
                    expected=connections*(2 if nat and family=="IPv4" and side=="server" else 1)
                    totals=tuple(sum(f.get(k,0) for f in rows) for k in ["count","client_sent","server_sent"])
                    if totals!=(expected,expected*115,expected*146):
                        raise ValueError(f"Go HTTP {family} {side}: {totals}, expected {expected} requests")
            if "ZERO_COPY_HTTP_DONE" not in serial:
                raise ValueError("zero-copy HTTP workload did not finish")
            for i in range(3):
                request=len(f"POST /zerocopy-body-{i} HTTP/1.1\r\nHost: native.test\r\nContent-Length: 4096\r\n\r\n")+4096
                response=len("HTTP/1.1 200 OK\r\nContent-Length: 4096\r\n\r\n")+4096
                for side in ["client","server"]:
                    rows=[f for t,f,path in http_points if t.get("server_port")=="40020" and t.get("conn_side")==side and path==f"/zerocopy-body-{i}"]
                    totals=tuple(sum(f.get(k,0) for f in rows) for k in ["count","client_sent","server_sent"])
                    if totals!=(zero_copy_rounds,request*zero_copy_rounds,response*zero_copy_rounds):
                        raise ValueError(f"zero-copy fixed body id={i} {side}: {totals}")
            # sendfile/splice expose byte ranges, not HTTP headers. Preserve
            # exact transactions where headers are observed; missing framing
            # must remain an explicit gap rather than a reconstructed success.
            for path in ["/zerocopy-hidden","/zerocopy-later"]:
                expected_request=len(f"GET {path} HTTP/1.1\r\nHost: native.test\r\n\r\n")
                for side in ["client","server"]:
                    rows=[f for t,f,p in http_points if t.get("server_port")=="40022" and t.get("conn_side")==side and p==path]
                    totals=tuple(sum(f.get(k,0) for f in rows) for k in ["count","client_sent","server_sent"])
                    expected=(0,0,0) if side=="client" else (zero_copy_rounds,expected_request*zero_copy_rounds,38*zero_copy_rounds)
                    if totals!=expected:
                        raise ValueError(f"zero-copy observed header {path} {side}: {totals}, expected {expected}")
            if any(t.get("server_port")=="40022" and t.get("conn_side")=="client" for t,f,p in http_points):
                raise ValueError("unobserved sendfile request header produced a client transaction")
            if "ZERO_COPY_SHUTDOWN_DONE" not in serial:
                raise ValueError("zero-copy shutdown traffic did not complete")
            unavailable_ports={"40024","40026","40028"}
            if any(t.get("server_port") in unavailable_ports for t,f,p in http_points):
                raise ValueError("unobserved sendfile request/response framing produced a complete transaction")
            chunks="800\r\n"+"c"*2048+"\r\n800\r\n"+"d"*2048+"\r\n0\r\nTrace-End: yes\r\n\r\n"
            chunk_request=len("POST /zerocopy-chunked HTTP/1.1\r\nHost: native.test\r\nTransfer-Encoding: chunked\r\n\r\n"+chunks)+len("GET /zerocopy-after-chunk HTTP/1.1\r\nHost: native.test\r\n\r\n")
            chunk_response=len("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n"+chunks)+38
            # L7's observation boundary must not weaken independent netflow
            # byte accounting, including the traffic immediately before shutdown.
            for port,written,read,rounds in [("40022",103,76,zero_copy_rounds),("40024",chunk_request,chunk_response,zero_copy_rounds),("40026",52,38,zero_copy_rounds),("40028",54,38,1)]:
                for side in ["client","server"]:
                    rows=[f for t,f in points if t.get("server_port")==port and t.get("conn_side")==side and t.get("transport")=="tcp"]
                    actual=tuple(sum(f.get(k,0) for f in rows) for k in ["bytes_written","bytes_read"])
                    expected=(written*rounds,read*rounds) if side=="client" else (read*rounds,written*rounds)
                    if actual!=expected:
                        raise ValueError(f"zero-copy TCP bytes {port} {side}: {actual}, expected {expected}")
            for event,reason in [("decoder","uncaptured_protocol_start"),("http_stream","truncated_(?:header|framing)")]:
                if not re.search(rf'bpf_events_dropped_total\{{component="l7flow",event="{event}",reason="{reason}"\}} [1-9]',serial):
                    raise ValueError(f"metadata-only framing gap was not reported: {event}/{reason}")
            if re.search(r'l7_payload_bytes_recovered_total [1-9]',serial):
                raise ValueError("removed supplemental L7 packet backend is still recovering payload")
            if re.search(r'bpf_events_dropped_total\{component="l7flow",event="kernel",reason="stream_order"\} [1-9]',serial):
                raise ValueError("ordinary or zero-copy I/O was rejected as a stream-order failure")
            if re.search(r'bpf_events_dropped_total\{component="l7flow",event="event_sequence",reason="(?:gap|wire_gap|close_wire_gap|late|duplicate_wire_range)"\} [1-9]',serial):
                raise ValueError("normal L7 streams produced continuity or ordering rejections")
            result["l7_zero_copy"]={"fixed_body_sides":6,"observed_header_sides":2,"unobserved_header_exports":0,"tcp_bytes_checked":True,"gap_counters_checked":True,"go_http_requests_per_family":connections,"rounds":zero_copy_rounds}
        if tls:
            for port in range(18443,18447):
                for side in ["client","server"]:
                    samples = [f for t,f,path in http_points if t.get("server_port")==str(port) and t.get("conn_side")==side and path=="/native-tls"]
                    totals = tuple(sum(f.get(k,0) for f in samples) for k in ["count","client_sent","server_sent"])
                    if totals != (1,4063,40):
                        raise ValueError(f"TLS port {port} {side}: {totals}, expected (1,4063,40)")
        elif any(path=="/native-tls" for _,_,path in http_points):
            raise ValueError("disabled TLS unexpectedly emitted plaintext records")
        modes=[(18480,"vector"),(18481,"message")]+([(18482,"socketcall")] if arch=="386" else [])
        for port,label in modes:
            for path in [f"/{label}-a",f"/{label}-b"]:
                for side in ["client","server"]:
                    samples=[f for t,f,p in http_points if t.get("server_port")==str(port) and t.get("conn_side")==side and p==path]
                    totals=tuple(sum(f.get(k,0) for f in samples) for k in ["count","client_sent","server_sent"])
                    if totals!=(1,39+len(label),40):
                        raise ValueError(f"{label} pipeline {path} {side}: {totals}")
        http_soak = re.search(r"SOAK_HTTP_DONE requests=(\d+) bytes=(\d+)", serial)
        if http_soak:
            requests, expected_bytes = map(int, http_soak.groups())
            if not soak or requests < 1 or expected_bytes != requests*128 or expected_bytes != int(soak[4]):
                raise ValueError("HTTP soak fixture totals disagree with application byte accounting")
            for side in ["client", "server"]:
                port = "40015" if soak_nat and side == "client" else "40014"
                rows = [f for t,f,path in http_points if t.get("server_port")==port and t.get("conn_side")==side and path=="/soak-http"]
                totals = tuple(sum(f.get(k,0) for f in rows) for k in ["count","client_sent","server_sent"])
                if totals != (requests, expected_bytes, expected_bytes) or any(f.get("status_code") != 200 for f in rows):
                    raise ValueError(f"continuous HTTP soak {side}: {totals}, expected {(requests,expected_bytes,expected_bytes)}")
            if soak_nat:
                client_rows = [(t,f) for t,f,path in http_points if t.get("server_port")=="40015" and t.get("conn_side")=="client" and path=="/soak-http"]
                missing_nat = sum(f.get("count",0) for t,f in client_rows if t.get("dst_nat_ip")!="10.23.0.1" or t.get("dst_nat_port")!="40014")
                if missing_nat:
                    raise ValueError(f"continuous HTTP soak client NAT missing/wrong: {missing_nat} transactions")
            result["http_soak"] = {"requests": requests, "sides": requests*2, "bytes_each_direction": expected_bytes, "client_nat_checked": bool(soak_nat)}
        if "CONCURRENT_CASE_OK requests=128" in serial:
            for i in range(128):
                for side in ["client", "server"]:
                    samples = [f for t,f,path in http_points if t.get("server_port")=="18490" and t.get("conn_side")==side and path==f"/concurrent-{i}"]
                    if sum(f.get("count",0) for f in samples)!=1 or any(f.get("status_code")!=200+i%4 for f in samples):
                        raise ValueError(f"shared socket request/response mismatch: id={i} side={side} samples={samples}")
            result["concurrent_l7"] = {"writers":4,"requests":128,"sides":256}
        result["l7"]={"openssl_modes":4 if tls else 0,"tls_sides":8 if tls else 0,"pipeline_sides":len(modes)*4,"request_bytes":4063,"response_bytes":40}
    if api_state_pressure:
        failure = re.search(r'dkebpf_exporter_bpf_events_dropped_total\{component="l7flow",event="kernel",reason="connections_full"\} (\d+)', serial)
        if "API_STATE_PRESSURE_DONE" not in serial or not failure or int(failure[1]) == 0:
            raise ValueError("L7 identity-map pressure did not produce explicit loss evidence")
        result["l7"]["connections_full"] = int(failure[1])
    return result


def validate_network_diagnostics(serial, require_queues=False, pressure=False, full_metrics=False):
    if "NETWORK_DIAGNOSTIC_FAULTS_DONE" not in serial:
        raise ValueError("network diagnostic fault fixture did not finish")
    uploads = serial.split("UPLOADS_BEGIN\n", 1)[1].split("METRICS_BEGIN", 1)[0]
    events, metrics, normal = [], [], []
    for line in uploads.splitlines():
        if not line.startswith("{"):
            continue
        upload = json.loads(line)
        for lp in upload["body"].splitlines():
            if lp.startswith("ebpf_network_event,"):
                if "/logging" not in upload["path"]:
                    raise ValueError("network events were not sent as logs")
                match = re.search(r'message=("(?:\\.|[^"\\])*")', lp)
                if not match:
                    raise ValueError("event is missing structured evidence")
                doc = json.loads(json.loads(match[1]))
                if doc["schema"] != "ebpf_network_event/v1" or len(doc["samples"]) > 3:
                    raise ValueError("invalid network event schema/sample bound")
                if any(","+tag+"=" in lp.split(" ", 1)[0] for tag in ["pid", "connection_id", "local_ip", "remote_ip", "service_port"]):
                    raise ValueError("network event has high-cardinality labels")
                events.append(doc)
            elif lp.startswith("ebpf_network,"):
                if "/metric" not in upload["path"]:
                    raise ValueError("network health was not sent as metrics")
                metrics.append(lp)
            elif lp.startswith("netflow,") and "dst_port=18080," in lp:
                normal.append(lp)
    types = {e["problem_type"] for e in events}
    required = {"connect_unreachable", "io_refused", "io_message_size", "dns_error_response", "dns_no_response", "listener_overflow"}
    if not required <= types:
        raise ValueError(f"missing network evidence: {required-types}; observed={types}")
    # Single resets are evidence on hard-error logs; standalone reset clues
    # require repeated observations under the current diagnostic log policy.
    if not any(e["entity"].get("protocol") == "tcp" and
               e["entity"].get("service_port") == 40010 and
               e["problem_type"] in {"tcp_received_reset", "io_reset", "tcp_socket_error"} and
               any(sample.get("received_resets", 0) > 0 for sample in e["samples"])
               for e in events):
        raise ValueError("reset fixture did not report received-reset evidence on TCP port 40010")
    for e in events:
        for sample in e["samples"]:
            if "query=missing.example.test" in sample.get("detail", ""):
                raise ValueError("normal NXDOMAIN was reported as a fault")
        if e["entity"].get("protocol") == "udp" and e["problem_type"].startswith("io_"):
            if e["entity"]["scope"] != "socket" or e["entity"].get("remote_ip"):
                raise ValueError("UDP asynchronous error was attributed to a current peer")
    if not metrics or not normal:
        raise ValueError("missing network metrics or normal netflow control")
    for lp in metrics:
        tags, values = lp.split(" ", 1)
        if not full_metrics and (",netns=" in tags or ",interface=" in tags or len(values.rsplit(" ", 1)[0].split(",")) != 40):
            raise ValueError("default network metric cardinality exceeded 40 node fields")
    if full_metrics and not any(",netns=" in lp.split(" ", 1)[0] for lp in metrics):
        raise ValueError("full network metric mode omitted namespace counters")
    for lp in normal:
        for name, value in re.findall(r'(?: |,)(io_errors_[a-z_]+|io_send_errors|io_recv_errors)=([0-9]+)i', lp):
            if int(value):
                raise ValueError(f"healthy TCP traffic produced a hard error: {name}={value}")
    if require_queues:
        if "listener_queue_full" not in types or not any('tcp_queue_snapshots_available=true' in lp for lp in metrics):
            raise ValueError("verified queue/listener evidence was unavailable")
        for capability in ["tcp_socket_errno", "listener_queue_snapshots"]:
            if not any(capability+"_available=true" in lp for lp in metrics):
                raise ValueError(f"verified {capability} was unavailable")
        samples = [s for e in events for s in e["samples"]]
        zero_window = any(s.get("state") == "ESTABLISHED" and s.get("queue_values_available") and
                          s.get("unsent_bytes", 0) > 0 and s.get("send_window_bytes") == 0 for s in samples)
        # A single probe is intentionally below the diagnostic log threshold.
        # Its contemporaneous socket snapshot must still prove the real queue.
        for line in serial.splitlines():
            if not line.startswith("TCP_DIAGNOSTICS port=40016 "):
                continue
            snapshot = json.loads(line.split(" ", 2)[2])
            zero_window |= any(row["tcp"]["state"] == "ESTABLISHED" and
                               row["faults"]["Flags"] & 4 and
                               row["faults"]["UnsentBytes"] > 0 and
                               row["faults"]["SendWindow"] == 0
                               for row in snapshot["connections"])
        if not zero_window:
            raise ValueError("zero-window fixture did not expose actual unsent bytes with a closed window")
        for s in samples:
            if s.get("state") == "CLOSE" and (s.get("queue_values_available") or
                    any(s.get(k, 0) for k in ["unacked_bytes", "unsent_bytes", "unread_bytes", "send_window_bytes"])):
                raise ValueError("terminal socket sequence changes were presented as a valid data queue")
    if pressure:
        if "capture_loss" not in types or not any(re.search(r'(?: |,)capture_loss_total=[1-9][0-9]*i', lp) for lp in metrics) or not any(
                e["problem_type"] == "capture_loss" and any(s.get("detail", "").startswith("flow_admission increment") for s in e["samples"]) for e in events):
            raise ValueError("intentional map admission loss was not reported to DataKit")
    return {"events": len(events), "metrics": len(metrics), "problem_types": sorted(types), "max_samples": max(len(e["samples"]) for e in events)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--require-diagnostic-offsets", action="store_true", help="require verified queue, window, socket error and listener evidence, including without BTF")
    parser.add_argument("--network-diagnostics", action="store_true", help="inject UDP, DNS, routing and listen-backlog faults and validate uploaded diagnostic channels")
    parser.add_argument("--full-network-metrics", action="store_true", help="enable optional per-namespace/interface network metrics")
    parser.add_argument("--api-state-pressure", action="store_true", help="overflow live L7 identities and require later TLS recovery")
    parser.add_argument("--wide-counter",action="store_true",help="transfer more than 4 GiB over a live socket")
    parser.add_argument("--kernel-log-level", type=int, choices=range(1,8), default=1, help="kernel console verbosity for diagnosing guest failures")
    parser.add_argument("--resource-sampling", type=int, default=0, help="guest proc resource sampling interval in seconds; zero disables")
    parser.add_argument("--cpus",type=int,default=1,help="guest vCPU count")
    parser.add_argument("--memory",type=int,default=512,help="isolated guest RAM in MiB (256..4096)")
    parser.add_argument("--zero-copy-rounds",type=int,default=1,help="repeat all zero-copy HTTP cases (1..100) with exact count validation")
    parser.add_argument("--l7-delay", type=int, default=50, help="start native L7 traffic after this many guest seconds")
    parser.add_argument("--l7-idle-seconds", type=int, default=0, help="pause the concurrent keep-alive L7 fixture halfway through its requests; include this time in --duration")
    parser.add_argument("--l7",action="store_true",help="native OpenSSL/vector fixture overlay")
    parser.add_argument("--l7-no-tls",action="store_true",help="enable plaintext L7 while verifying TLS remains disabled")
    parser.add_argument("--tls-only",action="store_true",help="request httpflow-tls without the httpflow option")
    parser.add_argument("--soak-http", action="store_true", help="use valid 128-byte HTTP exchanges throughout the soak and require exact L7 transaction/byte totals")
    parser.add_argument("--soak-nat", action="store_true", help="route the sustained TCP workload through DNAT")
    parser.add_argument("--soak-ipvs", action="store_true", help="use real IPVS NAT instead of iptables for the strict NAT soak; disposable VM requires ip_vs/ip_vs_rr modules and conntrack=1")
    parser.add_argument("--nat-reuse-stall", action="store_true", help="disposable VM only: reuse 1024 source ports and pause userspace collection for 8 seconds during NAT traffic")
    parser.add_argument("--soak-seconds", type=int, default=0, help="continuous concurrent TCP workload duration")
    parser.add_argument("--soak-concurrency", type=int, default=16, help="simultaneous sustained TCP clients")
    parser.add_argument("--late-attach", action="store_true", help="resume sockets established before collector attachment")
    parser.add_argument("--arch", choices=["386", "amd64"], default="386", help="native kernel/collector architecture")
    parser.add_argument("--kernel", type=Path, required=True)
    parser.add_argument("--busybox", type=Path, required=True, help="static i386 BusyBox")
    parser.add_argument("--binary", type=Path, required=True, help="linux/386 datakit-ebpf")
    parser.add_argument("--rootfs", type=Path, help="optional guest libraries/modules/tools overlay")
    parser.add_argument("--setup", type=Path, help="optional guest setup shell script")
    parser.add_argument("--nat", action="store_true", help="require the setup script to configure DNAT")
    parser.add_argument("--nat-followup",action="store_true",help="preexisting DNAT connection and real Pod veth ingress association")
    parser.add_argument("--nat-identity",action="store_true",help="reuse TCP/UDP four-tuples in two private namespaces with different DNAT backends")
    parser.add_argument("--retrans", action="store_true", help="require setup to drop TCP destination port 18083")
    parser.add_argument("--connections", type=int, default=20, help="short TCP connections per target")
    parser.add_argument("--docker-image", help="image containing qemu-system-i386 and cpio")
    parser.add_argument("--output", type=Path)
    parser.add_argument("--btf", action="store_true", help="keep guest BTF; default exercises runtime guessing")
    parser.add_argument("--duration", type=int, default=135, help="guest runtime seconds; full acceptance needs at least 125")
    parser.add_argument("--stall", type=int, default=0, help="SIGSTOP collector across traffic to overflow notification ring")
    parser.add_argument("--fail-uploads", type=int, default=0, help="reject initial netflow HTTP uploads with 503")
    parser.add_argument("--restart", action="store_true", help="restart after a successful reporting interval; output is memory-only")
    parser.add_argument("--pressure", action="store_true", help="1024-entry map, stalled collector and post-reclaim traffic")
    parser.add_argument("--trace", action="store_true", help="capture BPF diagnostic trace")
    parser.add_argument("--cpu-hotplug", action="store_true", help="start with the last CPU offline, then online/offline/online it and run L7 there")
    parser.add_argument("--require-lifecycle-loss", action="store_true", help="require independent native TCP lifecycle loss in this stalled run")
    parser.add_argument("--fast-open", action="store_true", help="queue data in an unacknowledged SYN to prove completed I/O is not establishment")
    args = parser.parse_args()
    if not 1 <= args.zero_copy_rounds <= 100 or args.zero_copy_rounds > 1 and not args.l7:
        parser.error("--zero-copy-rounds requires L7 and must be within 1..100")
    if args.resource_sampling < 0:
        parser.error("resource sampling interval must be nonnegative")
    if not 256 <= args.memory <= 4096:
        parser.error("--memory must be within 256..4096 MiB")
    if args.l7_no_tls and (not args.l7 or args.tls_only or args.api_state_pressure):
        parser.error("--l7-no-tls requires --l7 and excludes TLS-only/TLS-recovery pressure")
    if args.tls_only and not args.l7:
        parser.error("--tls-only requires --l7")
    if args.nat_followup and not args.nat:
        parser.error("--nat-followup requires --nat and veth/netfilter tools")
    if args.nat_identity and not args.nat:
        parser.error("--nat-identity requires --nat and the netfilter tools overlay")
    if args.fast_open and args.wide_counter:
        parser.error("Fast Open and wide-counter fixtures both reserve port 40018; run them separately")
    if args.fast_open and not args.setup:
        parser.error("Fast Open requires a setup script with packet filtering tools")
    if args.cpu_hotplug and (args.cpus < 2 or not args.l7 or args.stall or args.restart):
        parser.error("CPU hotplug requires >=2 CPUs, --l7, and a separate run from stall/restart")
    if args.require_lifecycle_loss and not args.stall:
        parser.error("native lifecycle loss requires --stall")
    if args.api_state_pressure and (not args.l7 or args.pressure or args.restart or args.stall):
        parser.error("L7 identity pressure requires --l7 and a separate run from netflow pressure/restart/stall")
    if args.restart and args.fail_uploads:
        parser.error("pending output is memory-only: test upload retry and restart separately")
    if args.soak_http and (not args.l7 or args.soak_seconds < 1):
        parser.error("--soak-http requires --l7 and positive --soak-seconds")
    if args.soak_http and args.cpu_hotplug and args.soak_seconds < 8:
        parser.error("active HTTP soak hotplug requires at least eight seconds of traffic")
    if args.soak_ipvs and not args.soak_nat:
        parser.error("--soak-ipvs requires --soak-nat")
    if args.nat_reuse_stall and (not args.soak_nat or args.soak_seconds < 60 or args.stall or args.restart):
        parser.error("--nat-reuse-stall requires a >=60-second NAT soak without other stall/restart modes")
    if args.soak_nat and (not args.nat or args.soak_seconds < 1):
        parser.error("--soak-nat requires --nat and positive --soak-seconds")
    if args.soak_seconds < 0 or args.soak_concurrency < 1 or args.soak_concurrency > 256:
        parser.error("soak seconds must be nonnegative and concurrency must be 1..256")
    if args.soak_seconds and (args.duration < args.soak_seconds + 120 or args.restart):
        parser.error("soak needs duration >= soak seconds + 120 and cannot be combined with restart")
    if args.connections < 1:
        parser.error("--connections must be positive")
    repo = Path(__file__).resolve().parents[5]
    output = args.output.resolve() if args.output else Path(tempfile.mkdtemp(prefix="dk-i386-"))
    output.mkdir(parents=True, exist_ok=True)
    root = output / "root"
    root.mkdir()  # Prevent overwriting artifacts from a previous run.
    if args.rootfs:
        shutil.copytree(args.rootfs, root, dirs_exist_ok=True, symlinks=True)
    for directory in ["bin", "proc", "sys", "dev", "tmp", "empty", "capture", "usr/local/datakit/externals"]:
        (root / directory).mkdir(parents=True, exist_ok=True)
    shutil.copy2(args.busybox, root / "bin/busybox")
    shutil.copy2(args.binary, root / "usr/local/datakit/externals/datakit-ebpf")
    shutil.copy2(args.kernel, output / "vmlinuz")
    shutil.copytree(repo / f"internal/plugins/externals/ebpf/internal/c/elf/linux_{args.arch}", root / "objects", dirs_exist_ok=True)
    if args.setup:
        shutil.copy2(args.setup, root / "setup")
    (root / "entropy").write_bytes(os.urandom(32))
    env = dict(os.environ, GOOS="linux", GOARCH=args.arch, CGO_ENABLED="0")
    for name in ["fixture", "seed", "bpfcheck"]:
        run([os.environ.get("GO", "go"), "build", "-o", str(root / name),
             f"./internal/plugins/externals/ebpf/vm/i386-{name}"], cwd=repo, env=env)
    if args.nat_followup:
        run([os.environ.get("GO", "go"), "build", "-o", str(root / "natmapcheck"), "./internal/plugins/externals/ebpf/vm/nat-mapcheck"], cwd=repo, env=env)
    if args.nat_followup:
        run([os.environ.get("GO", "go"), "test", "-c", "-ldflags=-s=false -w=false", "-o", str(root / "natgocheck"), "./internal/plugins/externals/ebpf/internal/conntrack"], cwd=repo, env=env)
    features = "ebpf-net,ebpf-conntrack" if args.nat else "ebpf-net"
    resource_start = ""
    resource_dump = ""
    if args.resource_sampling:
        resource_start = r"""(while kill -0 "$collector" 2>/dev/null; do { printf 'RESOURCE_SAMPLE uptime='; cut -d' ' -f1 /proc/uptime; printf 'PID=%s\n' "$collector"; cat /proc/"$collector"/stat /proc/"$collector"/io /proc/"$collector"/status 2>/dev/null; printf 'FD='; ls /proc/"$collector"/fd 2>/dev/null | wc -l; } >/capture/resource-latest.txt; cat /capture/resource-latest.txt >>/capture/resources.txt; { printf '\nRESOURCE_LIVE_BEGIN\n'; cat /capture/resource-latest.txt; printf 'RESOURCE_LIVE_END\n'; printf 'FIXTURE_PROGRESS_BEGIN\n%s\nFIXTURE_PROGRESS_END\n' "$(tail -n 12 /capture/fixture.log 2>/dev/null || true)"; } >/dev/ttyS1; sleep """ + str(args.resource_sampling) + "; done) &\nresource_sampler=$!"
        resource_dump = r"printf '\nRESOURCE_IO_BEGIN\n'; cat /capture/resources.txt || true"
    l7_ready_pattern = "api tracer starting" if args.l7_no_tls else "attached .* library probes to .*libssl"
    collector_cmd = f"/usr/local/datakit/externals/datakit-ebpf run --enabled {features} --netflow-udp {('--l7net-enabled httpflow' if args.l7_no_tls else '--l7net-enabled httpflow-tls' if args.tls_only else '--l7net-enabled httpflow,httpflow-tls') if args.l7 else ''} --datakit-apiserver 127.0.0.1:9529 --interval 60s --log-level debug --log /tmp/collector.log --pprof-host 127.0.0.1 --pprof-port 6060"
    wait_start = 0
    stages = []
    if args.cpu_hotplug:
        cpu = args.cpus - 1
        stages += ["sleep 35", f"echo 1 > /sys/devices/system/cpu/cpu{cpu}/online", "sleep 3", f"echo 0 > /sys/devices/system/cpu/cpu{cpu}/online", "sleep 2", f"echo 1 > /sys/devices/system/cpu/cpu{cpu}/online", f"taskset {1 << cpu:x} /tlsfixture {max(0,args.l7_delay-40)} >/capture/tls.log 2>&1 &"]
        wait_start = 40
        if args.soak_http:
            # Repeat after the HTTP soak is active, including migration back
            # onto a CPU whose perf ring has just been replaced.
            stages += ["for attempt in $(seq 1 120); do grep -q '^SOAK_HTTP_BEGIN$' /capture/fixture.log && break; sleep 1; done",
                       "grep -q '^SOAK_HTTP_BEGIN$' /capture/fixture.log",
                       f"sleep {args.soak_seconds // 2}", "echo SOAK_HTTP_HOTPLUG_BEGIN >>/capture/soak-hotplug.log",
                       f"echo 0 > /sys/devices/system/cpu/cpu{cpu}/online", "sleep 2",
                       f"echo 1 > /sys/devices/system/cpu/cpu{cpu}/online",
                       "echo SOAK_HTTP_HOTPLUG_END >>/capture/soak-hotplug.log"]
    if args.stall:
        if args.pressure:
            stages += ['for attempt in $(seq 1 160); do grep -q PRESSURE_READY /capture/fixture.log && break; sleep 1; done', 'grep -q PRESSURE_READY /capture/fixture.log']
        else:
            stages += ["sleep 14"]
        stages += ['kill -STOP "$collector"', f"sleep {args.stall}", 'kill -CONT "$collector"']
        wait_start = 14 + args.stall
    if args.restart:
        stages += [f"sleep {max(0,65-wait_start)}", 'kill -TERM "$collector"', 'wait "$collector" || true', f"{collector_cmd} >>/tmp/collector.stdout 2>&1 &", "collector=$!"]
        wait_start = max(65,wait_start)
    stages += ["stage_now=$(cut -d' ' -f1 /proc/uptime | cut -d. -f1)", f"stage_remaining=$(({args.duration} - stage_now + stage_started))", 'if [ "$stage_remaining" -gt 0 ]; then sleep "$stage_remaining"; fi']
    wait_script = "\n".join(stages)
    nat_reuse_stage = ""
    if args.nat_reuse_stall:
        nat_reuse_stage = r"""(while ! grep -q 'SOAK_NAT backend=40014' /capture/fixture.log; do sleep 1; done; sleep 10; echo NAT_REUSE_STALL_BEGIN >/dev/ttyS1; kill -STOP "$collector"; sleep 8; kill -CONT "$collector"; echo NAT_REUSE_STALL_END >/dev/ttyS1) &"""
    init = f"""#!/bin/busybox sh
set -eu
/bin/busybox --install -s /bin
completed=0
trap 'if [ "$completed" != 1 ]; then exec >/dev/ttyS1; echo "FIXTURE_FAILED: VM init exited before completion"; cat /tmp/collector.log /tmp/collector.stdout /capture/fixture.log 2>/dev/null || true; fi; poweroff -f' EXIT
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev
mount -t debugfs debugfs /sys/kernel/debug
ip link set lo up
echo 0 > /proc/sys/net/ipv6/conf/lo/accept_dad
# Keep ephemeral clients away from the fixture's reserved listening ports.
echo '{'49152 50175' if args.nat_reuse_stall else '49152 65535'}' > /proc/sys/net/ipv4/ip_local_port_range
{"echo 1 > /proc/sys/net/ipv4/tcp_tw_reuse" if args.nat_reuse_stall else ""}
ip addr add 10.23.0.1/24 dev lo
ip -6 addr add fd23::1/128 dev lo
/seed
uname -a
echo NETNS_LINK=$(readlink /proc/self/ns/net)
/bpfcheck /objects
{"cat /sys/kernel/debug/tracing/trace_pipe >/capture/bpftrace &" if args.trace else ""}
{"if [ -d /sys/kernel/btf ]; then mount -o bind /empty /sys/kernel/btf; fi" if not args.btf else ""}
if [ -f /setup ]; then /bin/sh /setup; fi
{"/natmapcheck /objects; DK_EBPF_NATIVE_NAT_TESTS=1 /natgocheck -test.run TestNativeNATMembershipRepair -test.v" if args.nat_followup else ""}
{f"echo 0 > /sys/devices/system/cpu/cpu{args.cpus-1}/online" if args.cpu_hotplug else ""}
{'echo 7 > /proc/sys/net/ipv4/tcp_fastopen; /usr/sbin/iptables-legacy -A OUTPUT -p tcp --dport 40018 -j DROP' if args.fast_open else ""}
export NETWORK_DIAGNOSTICS={int(args.network_diagnostics)}
export DKE_NETWORK_DIAGNOSTICS_FULL_METRICS={str(args.full_network_metrics).lower()}
export FAST_OPEN={int(args.fast_open)}
export NAT_EXPECTED={int(args.nat)}
export NAT_IDENTITY={int(args.nat_identity)}
export NAT_FOLLOWUP={int(args.nat_followup)}
export RETRANS_EXPECTED={int(args.retrans)}
export TCP_CONNECTIONS={args.connections}
export FAIL_UPLOADS={args.fail_uploads}
export COLLECTOR_STALL_SECONDS={args.stall}
export PRESSURE={int(args.pressure)}
export API_STATE_PRESSURE={int(args.api_state_pressure)}
export LATE_ATTACH={int(args.late_attach)}
export L7_ENABLED={int(args.l7)}
export L7_IDLE_SECONDS={args.l7_idle_seconds}
export ZERO_COPY_ROUNDS={args.zero_copy_rounds}
{"export L7_WAIT_READY=1" if args.l7 else ""}
export SOAK_HTTP={int(args.soak_http)}
export SOAK_NAT={int(args.soak_nat)}
export SOAK_IPVS={int(args.soak_ipvs)}
export SOAK_SECONDS={args.soak_seconds}
export WIDE_COUNTERS={int(args.wide_counter)}
export SOAK_CONCURRENCY={args.soak_concurrency}
export LD_LIBRARY_PATH=/usr/lib/i386-linux-gnu:/lib/i386-linux-gnu
{"export DK_EBPF_NETFLOW_MAP_MAX_ENTRIES=1024" if args.pressure else ""}
{"ulimit -n 4096; export DK_EBPF_L7FLOW_SK_MAP_MAX_ENTRIES=1024" if args.api_state_pressure else ""}
{"taskset 1 " if args.require_lifecycle_loss else ""}/fixture >/capture/fixture.log 2>&1 &
{f"/tlsfixture {args.l7_delay} >/capture/tls.log 2>&1 &" if args.l7 and not args.cpu_hotplug else ""}
{"sleep 2" if args.late_attach else ""}
{"for attempt in $(seq 1 100); do [ -e /tmp/nat-preexisting ] && break; sleep 0.1; done; [ -e /tmp/nat-preexisting ] || echo FIXTURE_FAILED: preexisting NAT not ready" if args.nat_followup else ""}
{collector_cmd} >/tmp/collector.stdout 2>&1 &
collector=$!
{resource_start}
{nat_reuse_stage}
{'(sleep 45; timeout 10 wget -q -O /capture/nat-debug.json "http://127.0.0.1:6060/debug/conntrack?port=19091&limit=32") &' if args.nat_followup else ""}
{f"(for attempt in $(seq 1 120); do if grep -q '{l7_ready_pattern}' /tmp/collector.log; then touch /tmp/l7-ready; exit 0; fi; sleep 1; done; echo L7_FIXTURE_FAILED: TLS discovery timed out >&2) &" if args.l7 else ""}
stage_started=$(cut -d' ' -f1 /proc/uptime | cut -d. -f1)
{wait_script}
echo STAGE_DIAGNOSTICS >/dev/ttyS1
timeout 10 wget -q -O /capture/diagnostics.json http://127.0.0.1:6060/debug/netflow?limit=1000 || echo DEBUG_FETCH_FAILED >/dev/ttyS1
timeout 10 wget -q -O /capture/metrics.prom http://127.0.0.1:6060/metrics || echo METRICS_FETCH_FAILED >/dev/ttyS1
{"touch /tmp/zero-copy-shutdown; for attempt in $(seq 1 1000); do [ -e /tmp/zero-copy-shutdown.done ] && break; sleep 0.01; done; [ -e /tmp/zero-copy-shutdown.done ] || echo FIXTURE_FAILED: shutdown traffic did not complete" if args.l7 else ""}
echo STAGE_SHUTDOWN >/dev/ttyS1
kill -TERM "$collector" || true
(sleep 20; if kill -0 "$collector" 2>/dev/null; then echo COLLECTOR_SHUTDOWN_TIMEOUT >/dev/ttyS1; kill -KILL "$collector"; fi) &
shutdown_guard=$!
wait "$collector" || true
kill "$shutdown_guard" 2>/dev/null || true
# Finish the sole live UART writer before exporting structured evidence.
{'wait "$resource_sampler" || true' if args.resource_sampling else ""}
if [ -e /var/lib/datakit-ebpf/netflow ]; then echo FIXTURE_FAILED: netflow created persistent state; fi
# Keep structured evidence on a UART separate from kernel console messages.
exec >/dev/ttyS1
printf '\\nCOLLECTOR_LOG_BEGIN\\n'
cat /tmp/collector.log /tmp/collector.stdout
cat /usr/local/datakit/externals/datakit-ebpf.stderr || true
printf '\\nFIXTURE_BEGIN\\n'
cat /capture/fixture.log
{"cat /capture/soak-hotplug.log" if args.soak_http and args.cpu_hotplug else ""}
{"cat /capture/nat-debug.json || true" if args.nat_followup else ""}
{"cat /capture/tls.log" if args.l7 else ""}
{"cat /capture/bpftrace" if args.trace else ""}
printf '\\nDIAGNOSTICS_BEGIN\\n'
cat /capture/diagnostics.json || true
printf '\\nUPLOADS_BEGIN\\n'
cat /capture/uploads.jsonl
printf '\\nMETRICS_BEGIN\\n'
cat /capture/metrics.prom || true
{resource_dump}
printf '\\nOFFSETS_BEGIN\\n'
cat /usr/local/datakit/externals/datakit-ebpf.offset
printf '\\nVM_DONE\\n'
completed=1
poweroff -f
"""
    (root / "init").write_text(init)
    (root / "init").chmod(0o755)
    if args.docker_image:
        run(["docker", "run", "--rm", "-v", f"{output}:/work", args.docker_image, "bash", "-c",
             "set -eo pipefail; cd /work/root; find . -print0 | cpio --null -o --format=newc | gzip -1 >/work/initrd.gz"],
            stdout=subprocess.DEVNULL)
    else:
        names = ["."] + [str(p.relative_to(root)) for p in root.rglob("*")]
        archive = run(["cpio", "--null", "-o", "--format=newc"], cwd=root,
                      input=("\0".join(names) + "\0").encode(), stdout=subprocess.PIPE).stdout
        with gzip.open(output / "initrd.gz", "wb", compresslevel=1) as stream:
            stream.write(archive)
    artifact_path = "/work/artifacts.log" if args.docker_image else str(output / "artifacts.log")
    qemu = ["qemu-system-i386" if args.arch == "386" else "qemu-system-x86_64", "-m", str(args.memory), "-smp", str(args.cpus), "-display", "none", "-monitor", "none", "-serial", "stdio", "-serial", "file:" + artifact_path, "-no-reboot",
            "-nic", "none", "-append", f"console=ttyS0 panic=-1 loglevel={args.kernel_log_level}"]
    if os.access("/dev/kvm", os.R_OK | os.W_OK):
        qemu += ["-enable-kvm", "-cpu", "host"]
    name = "dk-i386-" + uuid.uuid4().hex
    if args.docker_image:
        qemu += ["-kernel", "/work/vmlinuz", "-initrd", "/work/initrd.gz"]
        command = ["docker", "run", "--rm", "--name", name, "-v", f"{output}:/work"]
        if "-enable-kvm" in qemu:
            command += ["--device", "/dev/kvm"]
        command += [args.docker_image] + qemu
    else:
        command = qemu + ["-kernel", str(output / "vmlinuz"), "-initrd", str(output / "initrd.gz")]
    try:
        with (output / "serial.log").open("w") as serial:
            run(command, stdout=serial, stderr=subprocess.STDOUT, timeout=max(240, args.duration * 1.25 + 240))
    finally:
        if args.docker_image:
            subprocess.run(["docker", "rm", "-f", name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    evidence = output / "artifacts.log"
    if evidence.exists():
        serial = output / "serial.log"
        serial.write_text(serial.read_text() + "\n" + evidence.read_text())
    serial_text = strip_live_progress((output / "serial.log").read_text())
    if args.soak_seconds:
        text = serial_text
        completion = re.search(r"SOAK_DONE seconds=(\d+) concurrency=(\d+) connections=(\d+) bytes=(\d+)", text)
        if not completion or int(completion[1]) != args.soak_seconds or int(completion[2]) != args.soak_concurrency:
            raise ValueError("requested sustained workload did not complete")
        if args.soak_ipvs and "SOAK_IPVS backend=40014 destination=40015" not in text:
            raise AssertionError("IPVS fixture did not run")
        if args.soak_ipvs and args.nat_followup and not all(marker in text for marker in ["IPVS_PREEXISTING_SERVICE", "IPVS_CROSS_SERVICES", "IPVS_LAYOUT_WARMED connections=2"]):
            raise AssertionError("IPVS preexisting/cross-namespace fixtures did not run")
        if args.soak_nat and "SOAK_NAT backend=40014 destination=40015" not in text:
            raise ValueError("requested sustained workload did not traverse DNAT")
    if args.soak_http and not re.search(r"SOAK_HTTP_DONE requests=\d+ bytes=\d+", serial_text):
        raise ValueError("requested continuous HTTP soak did not complete")
    if args.soak_http and args.cpu_hotplug and not all(marker in serial_text for marker in ["SOAK_HTTP_HOTPLUG_BEGIN", "SOAK_HTTP_HOTPLUG_END"]):
        raise ValueError("active HTTP soak CPU hotplug did not complete")
    if args.nat_reuse_stall and ("NAT_REUSE_STALL_BEGIN" not in serial_text or "NAT_REUSE_STALL_END" not in serial_text):
        raise ValueError("NAT tuple-reuse collection pause did not complete")
    if args.wide_counter and "WIDE_COUNTER_DONE" not in serial_text:
        raise ValueError("wide-counter traffic did not finish")
    if args.nat_identity and serial_text.count("NAT_IDENTITY_CASE index=") != 2:
        raise ValueError("NAT namespace identity workload did not complete")
    if args.nat_followup:
        text=serial_text.replace("\r", "")
        if "NAT_PREEXISTING_DONE" not in text or "NAT_CROSS_DONE" not in text or "NAT_MAP_CHECK_OK" not in text:
            raise ValueError("NAT preexisting/veth workload incomplete")
    result = validate(serial_text.replace("\r", ""), args.nat, args.connections, args.retrans, args.stall, args.fail_uploads, args.pressure, args.arch, args.l7, args.api_state_pressure, args.cpu_hotplug, not args.l7_no_tls, args.zero_copy_rounds)
    result["acceleration"] = "kvm" if "-enable-kvm" in qemu else "tcg"
    if args.network_diagnostics:
        result["network_diagnostics"] = validate_network_diagnostics(serial_text.replace("\r", ""), args.btf or args.require_diagnostic_offsets, args.pressure, args.full_network_metrics)
    if args.fast_open:
        serial = serial_text.replace("\r", "")
        if "FAST_OPEN_CASE_OK queued_bytes=18 state=SYN_SENT" not in serial:
            raise ValueError("Fast Open SYN data case did not execute")
        result["fast_open"] = {"queued_bytes":18,"established":0,"failures":1}
    evidence = serial_text.replace("\r", "")
    health = json.loads(evidence.split("DIAGNOSTICS_BEGIN\n",1)[1].split("UPLOADS_BEGIN",1)[0].strip())["health"]
    if "native perf" in health["tcp_lifecycle_source"] and health["tcp_lifecycle_records"] == 0:
        raise ValueError("native lifecycle listener was enabled but received no records")
    if args.cpu_hotplug or args.require_lifecycle_loss:
        if args.cpu_hotplug and (health["tcp_lifecycle_online_cpus"] != list(range(args.cpus)) or not health["tcp_lifecycle_cpu_coverage_complete"]):
            raise ValueError(f"CPU hotplug lifecycle coverage incomplete: {health}")
        if args.require_lifecycle_loss and health["tcp_lifecycle_lost"] == 0:
            raise ValueError("native lifecycle rings did not actually lose records")
        result["tcp_lifecycle_health"] = health
    (output / "result.json").write_text(json.dumps(result, indent=2) + "\n")
    print(f"PASS: actual {args.arch} kernel, IPv4/IPv6 TCP/UDP, exact byte/packet counts, RTT, process, DNS, failed connections{' and DNAT' if args.nat else ''}. Artifacts: {output}")


if __name__ == "__main__":
    main()
