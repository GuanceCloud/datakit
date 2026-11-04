#!/usr/bin/env python3
"""Run three isolated DK/upgrader processes against production DCA OpenAPI."""

import argparse
import gzip
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import subprocess
import tempfile
import threading
import time
from urllib.error import HTTPError
from urllib.parse import parse_qs, urlencode, urlsplit
from urllib.request import Request, urlopen
import uuid


WORKSPACE = "wksp_openapi_e2e"
TEST_KEY = "synthetic-dca-instance-token-0123456789abcdef"


def request(url, method="GET", data=None, key=None, idem=None):
    headers = {"Content-Type": "application/json"}
    if key is not None:
        headers["Authorization"] = "Bearer " + key
        headers["X-Workspace-Uuid"] = WORKSPACE
    if idem:
        headers["Idempotency-Key"] = idem
    req = Request(url, data=json.dumps(data).encode() if data is not None else None, headers=headers, method=method)
    try:
        with urlopen(req, timeout=15) as response:
            return response.status, json.load(response)
    except HTTPError as error:
        return error.code, json.load(error)


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Fixture(BaseHTTPRequestHandler):
    scenario = None

    def log_message(self, *_args):
        pass

    def reply(self, value, status=200):
        body = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        self.handle_request()

    def do_POST(self):
        self.handle_request()

    def handle_request(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        path = urlsplit(self.path).path
        scenario = self.scenario
        if path in ("/datakit/version", "/datakit-v2/version"):
            self.reply({"version": "2.99.0" if path.startswith("/datakit-v2/") else "1.99.0", "commit": "local-preview"})
            return
        if path == "/api/v1/auth-token/get":
            code = parse_qs(urlsplit(self.path).query).get("auth_code", [""])[0]
            if code not in ("manager", "viewer"):
                self.reply({"success": False, "code": 401, "errorCode": "auth.failed"}, 401)
                return
            self.reply({"success": True, "code": 200, "content": {"token": "e2e-" + code, "workspaceUUID": WORKSPACE}})
            return
        if path == "/api/v1/workspace/account/permissions":
            token = self.headers.get("X-FT-Auth-Token")
            if token not in ("e2e-manager", "e2e-viewer"):
                self.reply({"success": False, "code": 401, "errorCode": "auth.failed"}, 401)
                return
            self.reply({"success": True, "code": 200, "content": {"permissions": ["dca.*"] if token == "e2e-manager" else [], "role": "customRole", "roles": ["customRole"]}})
            return
        if path in ("/api/v1/workspace/current", "/api/v1/workspace/query_list", "/api/v1/account/current"):
            workspace = {"uuid": WORKSPACE, "name": "OpenAPI 本地测试空间", "wsName": "OpenAPI 本地测试空间"}
            content = workspace if path.endswith("workspace/current") else {"data": [workspace]} if path.endswith("query_list") else {"name": "E2E Manager", "username": "e2e", "uuid": "acnt_e2e"}
            self.reply({"success": True, "code": 200, "content": content})
            return
        if path.startswith("/__supervisor/"):
            _, _, name, action = path.split("/")
            node = scenario.nodes[name]
            if action == "stop":
                scenario.stop_agent(node)
            elif action == "start":
                scenario.start_agent(node)
            elif action != "status":
                self.reply({}, 404)
                return
            state = "running" if node["agent"] and node["agent"].poll() is None else "stopped"
            self.send_response(200)
            self.end_headers()
            self.wfile.write(state.encode())
            return
        if path in ("/v1/workspace", "/v1/workspace/query"):
            self.reply({"content": [{"token": {"ws_uuid": WORKSPACE}}]})
            return
        if path == "/v1/datakit/pull":
            self.reply({"filters": {}, "pull_interval": 30000000000, "remote_pipelines": None})
            return
        if path.startswith("/v1/write/"):
            if self.headers.get("Content-Encoding") == "gzip":
                body = gzip.decompress(body)
            lines = body.decode(errors="replace")
            with scenario.lock:
                with (scenario.root / "uploads.log").open("a") as output:
                    output.write(lines + "\n")
                for line in lines.splitlines():
                    node = re.search(r"(?:^|,)e2e_node=([^, ]+)", line)
                    generation = re.search(r"(?:^|,)e2e_generation=([^, ]+)", line)
                    if node and generation:
                        scenario.metrics.add((node[1], generation[1]))
            self.reply({"success": True, "code": 200})
            return
        self.reply({"success": True, "code": 200, "content": {}})


class Scenario:
    def __init__(self, binary, root=None):
        self.root = Path(root).resolve() if root else Path(tempfile.mkdtemp(prefix="dca-openapi-e2e-"))
        if root and (not self.root.is_dir() or self.root.parent != Path(tempfile.gettempdir()).resolve() or not self.root.name.startswith("dca-openapi-e2e-")):
            raise ValueError("--root must name an existing temporary dca-openapi-e2e-* preview directory")
        self.binary = str(Path(binary).resolve())
        self.lock = threading.Lock()
        self.processes = []
        self.streams = []
        self.nodes = {}
        self.steps = []
        self.metrics = set()
        self.tasks = []
        self.service_actions = []
        self.env = dict(os.environ)
        self.env["DCA_OPENAPI_TOKEN"] = TEST_KEY

    def record(self, name, **evidence):
        self.steps.append({"name": name, "passed": True, **evidence})
        print("PASS " + name, flush=True)

    def spawn(self, args, log):
        stream = Path(log).open("ab")
        self.streams.append(stream)
        process = subprocess.Popen([self.binary, *args], env=self.env, stdout=stream, stderr=subprocess.STDOUT)
        self.processes.append(process)
        return process

    def start_agent(self, node):
        if node.get("agent") and node["agent"].poll() is None:
            return
        node["agent"] = self.spawn(node["args"], node["root"] / "agent-process.log")
        self.service_actions.append({"node": node["name"], "action": "start", "pid": node["agent"].pid})

    def stop_agent(self, node):
        process = node.get("agent")
        if process and process.poll() is None:
            process.terminate()
            try:
                process.wait(timeout=20)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=5)
            self.service_actions.append({"node": node["name"], "action": "stop", "pid": process.pid})

    def wait(self, predicate, message, timeout=75):
        deadline = time.monotonic() + timeout
        last = None
        while time.monotonic() < deadline:
            try:
                value = predicate()
                if value:
                    return value
            except (OSError, ValueError, KeyError) as error:
                last = str(error)
            time.sleep(0.5)
        raise AssertionError(f"{message}; last error: {last}")

    def api(self, path, method="GET", data=None, key=TEST_KEY, idem=None):
        return request(self.base + "/openapi/v1" + path, method, data, key, idem)

    def submit(self, payload):
        idem = uuid.uuid4().hex
        status, result = self.api("/tasks", "POST", payload, idem=idem)
        assert status == 202, (status, result)
        task = result["content"]["id"]
        self.tasks.append(task)
        self.wait(lambda: self.api("/tasks/" + task)[1]["content"]["task"]["state"] == "completed", "task completion " + task, timeout=150)
        status, result = self.api("/tasks/" + task + "/targets")
        assert status == 200
        return task, {item["host_id"]: item for item in result["content"]}, idem

    def payload(self, operation, generation="one", apply="save", targets=None):
        payload = {"operation": operation, "targets": targets or [{"host_id": n["host_id"]} for n in self.nodes.values()]}
        if operation in ("create", "update", "delete"):
            payload.update(input="cpu", file_name="openapi-e2e.conf", apply=apply)
            if operation != "delete":
                payload["content"] = f'[[inputs.cpu]]\n  interval = "1s"\n  percpu = false\n  enable_temperature = false\n[inputs.cpu.tags]\n  e2e_generation = "{generation}"\n'
        return payload

    def revisions(self):
        targets = []
        for node in self.nodes.values():
            query = urlencode({"input": "cpu", "file_name": "openapi-e2e.conf"})
            status, response = self.api("/hosts/" + node["host_id"] + "/collector-config?" + query)
            assert status == 200, response
            targets.append({"host_id": node["host_id"], "revision": response["content"]["revision"]})
        return targets

    def active(self, node):
        status, response = request(node["url"] + "/v1/dca/stat")
        assert status == 200
        entry = response["content"]["enabled_input_list"].get("cpu", {})
        return entry.get("instances", 0)

    def all_metrics(self, generation):
        with self.lock:
            return all((name, generation) in self.metrics for name in self.nodes)

    def start(self, web=None, listen_port=0):
        assert os.geteuid() == 0, "run as root inside isolated WSL/Linux so production restart permission checks are exercised"
        Fixture.scenario = self
        self.http = ThreadingHTTPServer(("127.0.0.1", 0), Fixture)
        threading.Thread(target=self.http.serve_forever, daemon=True).start()
        fixture = f"http://127.0.0.1:{self.http.server_port}"
        dca_port = listen_port or port()
        self.base = f"http://127.0.0.1:{dca_port}"
        if web:
            assert (Path(web) / "index.html").is_file(), "--web must contain a built index.html"
            shutil.copytree(web, self.root / "dca/public", dirs_exist_ok=True)
        self.spawn(["-component", "dca", "-root", str(self.root / "dca"), "-listen", f"127.0.0.1:{dca_port}", "-fixture", fixture], self.root / "dca-process.log")
        self.wait(lambda: self.api("/hosts")[0] == 200, "DCA startup")
        for index in range(3):
            name = f"node-{index + 1}"
            root = self.root / name
            root.mkdir(exist_ok=True)
            listen = f"127.0.0.1:{port()}"
            node = {"name": name, "root": root, "url": "http://" + listen,
                    "args": ["-component", "agent", "-root", str(root), "-listen", listen, "-node", name, "-fixture", fixture, "-dca", f"ws://127.0.0.1:{dca_port}/ws"]}
            self.nodes[name] = node
            self.start_agent(node)
            self.wait(lambda: request(node["url"] + "/v1/dca/info")[0] == 200, name + " DK startup")
            node["upgrader"] = self.spawn(["-component", "upgrader", "-root", str(root), "-listen", listen, "-node", name, "-fixture", fixture], root / "upgrader-process.log")
        hosts = self.wait(lambda: self.api("/hosts")[1]["content"] if len(self.api("/hosts")[1]["content"]) == 3 else None, "three registered nodes")
        for host in hosts:
            self.nodes[host["host_name"]]["host_id"] = host["host_id"]
        initial_pids = {name: node["agent"].pid for name, node in self.nodes.items()}
        self.record("three DKs and three upgraders registered", pids=initial_pids)
        return initial_pids

    def run(self):
        initial_pids = self.start()
        for credential in (None, "invalid", "synthetic-foreign", "synthetic-viewer"):
            assert self.api("/hosts", key=credential)[0] == 401
            assert self.api("/tasks", "POST", self.payload("create"), key=credential, idem=uuid.uuid4().hex)[0] == 401
        assert self.api("/hosts")[0] == 200
        self.record("deployment token required; other customers and missing credentials rejected")
        payload = self.payload("create", apply="reload")
        task, results, idem = self.submit(payload)
        assert all(row["state"] == "succeeded" for row in results.values()), results
        self.wait(lambda: self.all_metrics("one"), "actual CPU metrics generation one")
        assert all(self.active(node) == 1 for node in self.nodes.values())
        self.record("batch create and real collector reload", task=task, results=results)
        status, repeat = self.api("/tasks", "POST", payload, idem=idem)
        assert status == 200 and repeat["content"]["id"] == task
        assert self.api("/tasks", "POST", self.payload("create", generation="changed"), idem=idem)[0] == 409
        self.record("idempotent submission does not duplicate a task")
        targets = self.revisions()
        edited = self.nodes["node-3"]["root"] / "agent/conf.d/cpu/openapi-e2e.conf"
        edited.write_text(edited.read_text() + "\n# concurrent local edit\n")
        task, results, _ = self.submit(self.payload("update", "two", "reload", targets))
        conflict = self.nodes["node-3"]["host_id"]
        assert results[conflict]["error_code"] == "collector.config.conflict", results
        assert all(row["state"] == "succeeded" for host, row in results.items() if host != conflict)
        assert "concurrent local edit" in edited.read_text()
        self.record("stale revision fails on one node while other nodes complete", task=task, results=results)
        target = [item for item in self.revisions() if item["host_id"] == conflict]
        task, results, _ = self.submit(self.payload("update", "two", "reload", target))
        assert results[conflict]["state"] == "succeeded", results
        self.wait(lambda: self.all_metrics("two"), "actual CPU metrics generation two")
        self.record("refresh revision and repair failed node", task=task)
        task, results, _ = self.submit(self.payload("delete", apply="reload", targets=self.revisions()))
        assert all(row["state"] == "succeeded" for row in results.values()), results
        self.wait(lambda: all(self.active(node) == 0 for node in self.nodes.values()), "CPU collectors stopped after delete/reload")
        assert all(not (node["root"] / "agent/conf.d/cpu/openapi-e2e.conf").exists() for node in self.nodes.values())
        self.record("batch delete removes files and stops active collectors", task=task)
        task, results, _ = self.submit(self.payload("create", "three"))
        assert all(row["state"] == "succeeded" for row in results.values()), results
        assert all(self.active(node) == 0 for node in self.nodes.values())
        self.record("save-only does not start a collector", task=task)
        task, results, _ = self.submit(self.payload("restart"))
        assert all(row["state"] == "succeeded" for row in results.values()), results
        new_pids = {name: node["agent"].pid for name, node in self.nodes.items()}
        assert all(new_pids[name] != initial_pids[name] for name in self.nodes)
        self.wait(lambda: self.all_metrics("three"), "metrics after actual process restart")
        self.record("batch restart uses production upgrader and changes all DK PIDs", task=task, before=initial_pids, after=new_pids)
        task, results, _ = self.submit(self.payload("delete", apply="reload", targets=self.revisions()))
        assert all(row["state"] == "succeeded" for row in results.values()), results
        self.stop_agent(self.nodes["node-3"])
        task, results, _ = self.submit(self.payload("create"))
        assert results[conflict]["state"] == "failed", results
        assert all(row["state"] == "succeeded" for host, row in results.items() if host != conflict), results
        self.record("unavailable DK fails without stopping the remaining nodes", task=task, results=results)

    def close(self):
        for process in reversed(self.processes):
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=20)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
        for name in ("http",):
            if hasattr(self, name):
                getattr(self, name).shutdown()
                getattr(self, name).server_close()
        for stream in self.streams:
            stream.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--serve", action="store_true", help="keep three isolated nodes available for browser/API inspection")
    parser.add_argument("--web", help="built DCA frontend directory (required with --serve)")
    parser.add_argument("--duration", type=int, default=7200, help="preview lifetime in seconds, maximum 7200")
    parser.add_argument("--port", type=int, default=0, help="DCA preview port (0 allocates a free port)")
    parser.add_argument("--root", help="reuse a stopped preview directory, preserving configurations and task history")
    args = parser.parse_args()
    if args.serve and (not args.web or not 1 <= args.duration <= 7200):
        parser.error("--serve requires --web and --duration between 1 and 7200")
    if args.port and (not args.serve or not 1024 <= args.port <= 65535):
        parser.error("--port requires --serve and a port between 1024 and 65535")
    if args.root and not args.serve:
        parser.error("--root is supported only with --serve")
    scenario = Scenario(args.binary, args.root)
    print("E2E root: " + str(scenario.root), flush=True)
    error = None
    stopped = threading.Event()
    for sig in (signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, lambda *_args: stopped.set())
    try:
        if args.serve:
            scenario.start(args.web, args.port)
            missing = [{"host_id": node["host_id"]} for node in scenario.nodes.values() if not (node["root"] / "agent/conf.d/cpu/openapi-e2e.conf").is_file()]
            if missing:
                _, results, _ = scenario.submit(scenario.payload("create", apply="reload", targets=missing))
                assert all(row["state"] == "succeeded" for row in results.values()), results
            environment = {"url": scenario.base, "login_url": scenario.base + "/sso/login?code=manager", "api_token": TEST_KEY,
                           "nodes": {name: {"url": node["url"], "host_id": node["host_id"]} for name, node in scenario.nodes.items()},
                           "root": str(scenario.root), "expires_at": time.time() + args.duration}
            (scenario.root / "environment.json").write_text(json.dumps(environment, indent=2))
            print("PREVIEW " + json.dumps(environment), flush=True)
            stopped.wait(args.duration)
        else:
            scenario.run()
    except Exception as exception:
        error = f"{type(exception).__name__}: {exception}"
        print("FAIL " + error, flush=True)
    finally:
        scenario.close()
    report = {"passed": error is None, "error": error, "nodes": 3, "steps": scenario.steps,
              "task_ids": scenario.tasks, "authentication": "deployment Bearer token",
              "service_actions": scenario.service_actions, "root": str(scenario.root),
              "fixtures": ["Guance browser SSO/permissions and Dataway", "OS service manager delegates only to owned subprocesses"],
              "real_components": ["DCA HTTP server", "DK core and CPU collector", "upgrader HTTP/WebSocket handlers", "DK process restart"]}
    (scenario.root / "report.json").write_text(json.dumps(report, indent=2, ensure_ascii=False))
    print("Report: " + str(scenario.root / "report.json"), flush=True)
    return 1 if error else 0


if __name__ == "__main__":
    raise SystemExit(main())
