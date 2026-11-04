#!/usr/bin/env python3
"""Use real Guance authentication with three isolated DK/upgrader processes.

By default DK Dataway responses and the child-process service manager are fixtures.
Pass --dataway-url-file to send real host/collector data to a test workspace.
DCA console SSO and browser permissions use the supplied origins.
OpenAPI uses a deployment-owned Bearer token.
No API Key is created, embedded or persisted by this runner.
"""

import argparse
from http.server import ThreadingHTTPServer
import json
import os
from pathlib import Path
import shutil
import signal
import secrets
import threading
from urllib.parse import urlsplit

import simulate
from simulate import Fixture, Scenario, port, request


def origin(value):
    parsed = urlsplit(value)
    if parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password or parsed.path not in ("", "/") or parsed.query or parsed.fragment:
        raise argparse.ArgumentTypeError("an HTTPS origin without credentials is required")
    return value.rstrip("/")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--web", required=True)
    parser.add_argument("--console-api", required=True, type=origin)
    parser.add_argument("--console-web", required=True, type=origin)
    parser.add_argument("--workspace", required=True)
    parser.add_argument("--dataway-url-file", type=Path, help="private file containing an existing test-space Dataway URL; enables real uploads")
    parser.add_argument("--root", help="reuse a stopped temporary preview directory")
    parser.add_argument("--port", type=int, default=57298)
    parser.add_argument("--duration", type=int, default=7200)
    args = parser.parse_args()
    if not args.workspace.startswith("wksp_") or not 1024 <= args.port <= 65535 or not 1 <= args.duration <= 7200:
        parser.error("workspace, port or duration is invalid")
    if os.geteuid() != 0:
        parser.error("root is required for the isolated upgrader")
    if not (Path(args.web) / "index.html").is_file():
        parser.error("--web must contain the production frontend build")

    simulate.WORKSPACE = args.workspace
    s = Scenario(args.binary, root=args.root)
    token_path = s.root / "openapi-token"
    s.env["DCA_OPENAPI_TOKEN"] = os.environ.get("DCA_OPENAPI_TOKEN") or (token_path.read_text() if token_path.exists() else secrets.token_urlsafe(32))
    token_path.write_text(s.env["DCA_OPENAPI_TOKEN"])
    token_path.chmod(0o600)
    if args.dataway_url_file:
        source = args.dataway_url_file.resolve()
        if not source.is_file():
            parser.error("--dataway-url-file must name a private existing file")
        private_file = s.root / "dataway-url"
        private_file.write_bytes(source.read_bytes())
        private_file.chmod(0o600)
        s.env["DCA_E2E_DATAWAY_FILE"] = str(private_file)
    stopping = threading.Event()
    for signum in (signal.SIGTERM, signal.SIGINT):
        signal.signal(signum, lambda *_args: stopping.set())
    print("Real-platform E2E root: " + str(s.root), flush=True)
    try:
        Fixture.scenario = s
        s.http = ThreadingHTTPServer(("127.0.0.1", 0), Fixture)
        threading.Thread(target=s.http.serve_forever, daemon=True).start()
        fixture = f"http://127.0.0.1:{s.http.server_port}"
        s.base = f"http://127.0.0.1:{args.port}"
        shutil.copytree(args.web, s.root / "dca/public", dirs_exist_ok=True)
        s.spawn(["-component", "dca", "-root", str(s.root / "dca"), "-listen", f"127.0.0.1:{args.port}",
                 "-fixture", args.console_api, "-console-web", args.console_web, "-static-base", fixture], s.root / "dca-process.log")
        s.wait(lambda: request(s.base + "/openapi/v1/hosts")[0] == 401, "real-platform DCA startup")
        for index in range(3):
            name = f"dca-e2e-node-{index + 1}"
            root = s.root / name
            root.mkdir(exist_ok=True)
            if args.dataway_url_file:
                conf = root / "agent/conf.d"
                (conf / "hostobject").mkdir(parents=True, exist_ok=True)
                (conf / "cpu").mkdir(parents=True, exist_ok=True)
                host_file = conf / "hostobject/dca-e2e-host.conf"
                cpu_file = conf / "cpu/dca-e2e-cpu.conf"
                if not host_file.exists():
                    host_file.write_text('[inputs.hostobject]\ndisable_cloud_provider_sync = true\n[inputs.hostobject.tags]\ndca_e2e = "real-workspace"\n')
                if not cpu_file.exists():
                    cpu_file.write_text('[[inputs.cpu]]\ninterval = "5s"\npercpu = false\nenable_temperature = false\n[inputs.cpu.tags]\ndca_e2e = "real-workspace"\n')
            listen = f"127.0.0.1:{port()}"
            node = {"name": name, "root": root, "url": "http://" + listen,
                    "args": ["-component", "agent", "-root", str(root), "-listen", listen,
                             "-node", name, "-fixture", fixture, "-dca", f"ws://127.0.0.1:{args.port}/ws"]}
            s.nodes[name] = node
            s.start_agent(node)
            s.wait(lambda: request(node["url"] + "/v1/dca/info")[0] == 200, name + " startup")
            node["upgrader"] = s.spawn(["-component", "upgrader", "-root", str(root), "-listen", listen,
                                       "-node", name, "-fixture", fixture], root / "upgrader-process.log")
        if args.dataway_url_file:
            def registered_in_expected_space():
                status, result = request(s.base + "/openapi/v1/hosts", key=s.env["DCA_OPENAPI_TOKEN"])
                return status == 200 and len(result["content"]) == 3
            s.wait(registered_in_expected_space, "three native DKs resolve the expected real workspace", timeout=90)
        environment = {"url": "http://localhost:" + str(args.port), "workspace": args.workspace,
                       "console_api": args.console_api, "console_web": args.console_web, "token_file": str(token_path),
                       "root": str(s.root), "nodes": {name: {"url": n["url"], "root": str(n["root"])} for name, n in s.nodes.items()},
                       "real_browser_authentication": True, "openapi_authentication": "deployment token", "dataway": "real test workspace" if args.dataway_url_file else "local fixture; no uploads to Guance", "release_metadata": "local fixture"}
        (s.root / "environment.json").write_text(json.dumps(environment, indent=2))
        print("READY " + json.dumps(environment), flush=True)
        stopping.wait(args.duration)
    finally:
        s.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
