#!/usr/bin/env python3
"""Opt-in, isolated component measurements; traced timings are not performance results.

Synthetic PID trees do not reproduce procfs traversal or physical disk latency.
"""
# Unless explicitly stated otherwise all files in this repository are licensed
# under the MIT License.
# Copyright 2021-present Guance, Inc.

from pathlib import Path
import os, sys, json, time, subprocess, signal, re, hashlib, argparse, shutil
lab = None
clock = os.sysconf(os.sysconf_names['SC_CLK_TCK'])

def proc(pid):
    root = Path('/proc') / str(pid)
    status = (root / 'status').read_text()
    data = {}
    for k in ['VmRSS', 'VmHWM', 'VmSize', 'Threads', 'TracerPid']:
        m = re.search('^' + k + ':\\s+(\\d+)', status, re.M)
        if m:
            data[k] = int(m.group(1))
    st = (root / 'stat').read_text().rsplit(')', 1)[1].split()
    data['cpu_seconds'] = (int(st[11]) + int(st[12])) / clock
    data['fd'] = len(list((root / 'fd').iterdir()))
    data['tasks'] = len(list((root / 'task').iterdir()))
    data['io_available'] = (root / 'io').exists()
    data['io'] = {k: int(v) for (k, v) in (line.split(':') for line in (root / 'io').read_text().splitlines())} if data['io_available'] else {}
    data['netns'] = (root / 'ns/net').readlink().as_posix()
    namespaces = set()
    for task in (root / 'task').iterdir():
        try:
            namespaces.add(os.readlink(task / 'ns/net'))
        except FileNotFoundError:
            pass
    data['thread_netns'] = sorted(namespaces)
    return data

def wait_file(file, p, timeout):
    deadline = time.monotonic() + timeout
    while not file.exists():
        if p.poll() is not None:
            raise RuntimeError('workload exited early: ' + str(p.returncode))
        if time.monotonic() > deadline:
            raise TimeoutError(str(file))
        time.sleep(0.01)

def run(kind, n=4000, traced=False, profile=False, map_lines=16):
    name = kind + '-' + str(n) + ('-trace' if traced else '-plain') + ('-profile' if profile else '') + ('-maps' + str(map_lines) if map_lines != 16 else '')
    out = lab / name
    revision = 1
    while out.exists():
        revision += 1
        out = lab / (name + '-r' + str(revision))
    out.mkdir()
    name = out.name
    if kind.startswith('capture-'):
        raise ValueError('L7 supplemental packet capture was removed; historical capture plans are not runnable')
    socket = kind.startswith('namespace-') or kind.startswith('listen-')
    target = lab / ('l4log.test' if socket else 'procwatch.test')
    env = dict(os.environ, TMPDIR=str(lab / 'tmp'), DK_EBPF_RESOURCE_INTEGRATION='1', DK_EBPF_RESOURCE_GATE=str(out), DK_EBPF_RESOURCE_CASE=kind, DK_EBPF_RESOURCE_PIDS=str(n), DK_EBPF_RESOURCE_BINARY=str(lab / 'go-fixture'), DK_EBPF_RESOURCE_NS=str(n), DK_EBPF_RESOURCE_CONNECTIONS=str(n), GOMAXPROCS='4', DK_EBPF_RESOURCE_PROFILE='1' if profile else '0', DK_EBPF_RESOURCE_MAP_LINES=str(map_lines))
    test = 'TestSocketResourceWorkload' if socket else 'TestProcResourceWorkload'
    setup = 'ip link set lo up && exec "$@"'
    args = ['unshare', '--net', '--mount'] + (['--pid', '--fork', '--mount-proc'] if socket else []) + ['--propagation', 'private', 'bash', '-c', setup, 'resource-workload', str(target), '-test.run', '^' + test + '$', '-test.v', '-test.timeout', '240s']
    binary_sha = hashlib.sha256(target.read_bytes()).hexdigest()
    tracer = None
    with (out / 'workload.log').open('w') as log:
        p = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT, text=True)
        try:
            wait_file(out / 'ready', p, 120)
            target_pid = p.pid
            if socket:
                children = (Path('/proc') / str(p.pid) / 'task' / str(p.pid) / 'children').read_text().split()
                if len(children) != 1:
                    raise RuntimeError('ambiguous isolated workload PID')
                target_pid = int(children[0])
            if traced:
                calls = 'openat,read,pread64,readlink,readlinkat,newfstatat,fstat,statx,getdents64,close,clock_gettime,setns,socket,socketpair,bind,getsockname,setsockopt,sendto,sendmsg,recvfrom,recvmsg,connect,accept4,ioctl,mmap,munmap'
                tracer = subprocess.Popen(['strace', '-f', '-C', '-s', '0', '-e', 'raw=read,pread64', '-e', 'trace=' + calls, '-o', str(out / 'strace.log'), '-p', str(target_pid)], stdout=subprocess.DEVNULL, stderr=(out / 'strace-attach.log').open('w'))
                deadline = time.monotonic() + 10
                while proc(target_pid).get('TracerPid', 0) == 0:
                    if tracer.poll() is not None:
                        raise RuntimeError('strace attach failed')
                    if time.monotonic() > deadline:
                        raise TimeoutError('strace attach')
                    time.sleep(0.01)
            before = proc(target_pid)
            begin = time.monotonic()
            samples = []
            (out / 'start').write_text('start')
            deadline = time.monotonic() + 150
            while not (out / 'done').exists():
                if p.poll() is not None:
                    raise RuntimeError('workload failed: ' + str(p.returncode))
                samples.append(proc(target_pid))
                if time.monotonic() > deadline:
                    raise TimeoutError('workload')
                time.sleep(0.02)
            after = proc(target_pid)
            wall = time.monotonic() - begin
            if tracer is not None:
                tracer.send_signal(signal.SIGINT)
                tracer.wait(timeout=10)
            result = {'binary_sha256': binary_sha, 'name': name, 'kind': kind, 'parameter': n, 'traced': traced, 'profile': profile, 'args': args, 'before': before, 'after': after, 'wall_seconds': wall, 'cpu_seconds': after['cpu_seconds'] - before['cpu_seconds'], 'peak_sample_RSS_MiB': max([before['VmRSS'], after['VmRSS']] + [x['VmRSS'] for x in samples]) / 1024, 'peak_sample_FDs': max([before['fd'], after['fd']] + [x['fd'] for x in samples]), 'peak_sample_threads': max([before['Threads'], after['Threads']] + [x['Threads'] for x in samples]), 'io_delta': {k: after['io'][k] - before['io'][k] for k in after['io']}, 'work': json.loads((out / 'result.json').read_text()), 'samples': samples}
            (out / 'release').write_text('release')
            result['exit'] = p.wait(timeout=20)
            if result['exit'] != 0:
                raise RuntimeError('workload failed at cleanup')
            result['fd_balanced'] = before['fd'] == after['fd']
            result['namespace_restored'] = before['thread_netns'] == after['thread_netns']
            phase = result['work']
            result['phase_cpu_seconds'] = (phase.get('cpu_user_ns', 0) + phase.get('cpu_system_ns', 0)) / 1e9
            (out / 'measurement.json').write_text(json.dumps(result, indent=2))
            if not result['fd_balanced']:
                raise RuntimeError('FD growth across measured operations')
            if not result['namespace_restored']:
                raise RuntimeError('thread namespace not restored')
            print(name, 'cpu', round(result['phase_cpu_seconds'], 6), 'wall', round(wall, 3), 'RSS', round(result['peak_sample_RSS_MiB'], 2), 'FD', before['fd'], after['fd'], 'threads', before['Threads'], after['Threads'], 'read_bytes', result['io_delta'].get('read_bytes'), flush=True)
            return result
        except BaseException:
            if tracer is not None and tracer.poll() is None:
                tracer.send_signal(signal.SIGINT)
                tracer.wait(timeout=10)
            if p.poll() is None:
                if socket and 'target_pid' in locals() and (target_pid != p.pid):
                    try:
                        os.kill(target_pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                p.terminate()
                try:
                    p.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()
            print(name, 'FAILED', (out / 'workload.log').read_text()[-5000:], flush=True)
            raise

def build_fixtures(go, repo):
    lab.mkdir(parents=True, exist_ok=True)
    (lab / 'tmp').mkdir(exist_ok=True)
    builds = []
    for package in ['procwatch', 'l4log', 'l7flow']:
        target = lab / (package + '.test')
        command = [go, 'test', '-mod=vendor', '-c', '-o', str(target), './internal/plugins/externals/ebpf/internal/' + package]
        subprocess.run(command, cwd=repo, check=True)
        builds.append({'command': command, 'sha256': hashlib.sha256(target.read_bytes()).hexdigest()})
    fixture = lab / 'fixture.go'
    fixture.write_text('package main\nimport ("runtime";"time")\nfunc main(){runtime.Gosched();time.Sleep(time.Second)}\n')
    command = [go, 'build', '-o', str(lab / 'go-fixture'), str(fixture)]
    subprocess.run(command, cwd=repo, env=dict(os.environ, CGO_ENABLED='0'), check=True)
    builds.append({'command': command, 'sha256': hashlib.sha256((lab / 'go-fixture').read_bytes()).hexdigest()})
    (lab / 'build-manifest.json').write_text(json.dumps({'builds': builds, 'head': subprocess.check_output(['git', '-c', 'safe.directory=' + str(repo), 'rev-parse', 'HEAD'], cwd=repo, text=True).strip(), 'go': subprocess.check_output([go, 'version'], text=True).strip()}, indent=2))

def main():
    global lab
    parser = argparse.ArgumentParser(description='Measure opt-in eBPF resource workloads in private namespaces. Plan rows are [case, count, traced, Go CPU profile, maps lines]; trailing items are optional.')
    parser.add_argument('--artifacts', type=Path, required=True)
    parser.add_argument('--plan', type=Path, required=True)
    parser.add_argument('--build', action='store_true')
    parser.add_argument('--go', default=os.environ.get('GO', shutil.which('go')))
    args = parser.parse_args()
    if os.geteuid() != 0:
        parser.error('run inside the local Linux test environment as root; every workload starts in private network/mount namespaces')
    lab = args.artifacts.resolve()
    lab.mkdir(parents=True, exist_ok=True)
    (lab / 'tmp').mkdir(exist_ok=True)
    if args.build:
        if not args.go:
            parser.error('Go is not available; provide --go')
        build_fixtures(args.go, Path(__file__).resolve().parents[5])
    plan = json.loads(args.plan.read_text())
    if not isinstance(plan, list) or not plan:
        parser.error('plan must be a nonempty array')
    for row in plan:
        run(*row)
    print('finished', len(plan), 'resource cases', flush=True)
if __name__ == '__main__':
    main()
