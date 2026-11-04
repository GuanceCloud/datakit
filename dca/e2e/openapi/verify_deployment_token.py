#!/usr/bin/env python3
"""Verify deployment-token authorization and CRUD on an isolated live preview."""

import argparse
import hashlib
import json
from pathlib import Path
import sqlite3
import time
from urllib.error import HTTPError
from urllib.parse import urlencode, urlsplit
from urllib.request import Request, urlopen
import uuid


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--environment", type=Path, required=True)
    args = parser.parse_args()
    env = json.loads(args.environment.read_text())
    assert urlsplit(env["url"]).hostname in ("localhost", "127.0.0.1")
    token = Path(env["token_file"]).read_text()
    workspace = env["workspace"]
    base = env["url"] + "/openapi/v1"
    steps, tasks = [], []

    def call(path, method="GET", body=None, credential=token, space=None, extra=None):
        headers = {"Content-Type": "application/json", "Idempotency-Key": uuid.uuid4().hex}
        if space is not None:
            headers["X-Workspace-Uuid"] = space
        if credential is not None:
            headers["Authorization"] = "Bearer " + credential
        headers.update(extra or {})
        req = Request(base + path, data=json.dumps(body).encode() if body is not None else None, headers=headers, method=method)
        try:
            with urlopen(req, timeout=20) as response:
                return response.status, json.load(response)
        except HTTPError as error:
            return error.code, json.load(error)

    def record(name, **evidence):
        steps.append({"name": name, "passed": True, **evidence})
        print("PASS " + name, flush=True)

    def submit(operation, content="", targets=None):
        payload = {"operation": operation, "input": "mem", "file_name": "deployment-token-e2e.conf", "apply": "reload", "targets": targets or [{"host_id": host["host_id"]} for host in hosts]}
        if operation != "delete":
            payload["content"] = content
        status, value = call("/tasks", "POST", payload)
        assert status == 202, value
        task_id = value["content"]["id"]
        tasks.append(task_id)
        deadline = time.monotonic() + 90
        while time.monotonic() < deadline:
            status, value = call("/tasks/" + task_id)
            assert status == 200, value
            if value["content"]["task"]["state"] == "completed":
                break
            time.sleep(0.25)
        else:
            raise AssertionError("task did not complete")
        status, value = call("/tasks/" + task_id + "/targets")
        assert status == 200 and len(value["content"]) == 3, value
        assert all(row["state"] == "succeeded" for row in value["content"]), value
        return task_id, value["content"]

    for credential in (None, "different-customer-deployment-token-0123456789"):
        for path in ("/hosts", "/tasks/foreign-task", "/hosts/foreign/snmp-profiles"):
            status, value = call(path, credential=credential, extra={"DF-API-KEY": "another-customers-guance-key"})
            assert status == 401, value
    record("missing token, other deployment token and Guance API Key alone rejected")
    assert call("/hosts", space="")[0] == 400
    record("explicitly invalid workspace selector rejected")
    status, discovered = call("/workspaces")
    assert status == 200 and discovered["content"] == [{"workspace_uuid": workspace, "host_count": 3}], discovered
    record("deployment token discovers workspace UUID and host count without a workspace header")
    status, value = call("/hosts")
    assert status == 200, value
    hosts = value["content"]
    assert len(hosts) == 3 and all(host["host_name"] in env["nodes"] for host in hosts), hosts
    assert all(name.startswith("dca-e2e-node-") for name in env["nodes"])
    record("single workspace inferred for host listing and subsequent operations", hosts=[host["host_name"] for host in hosts])
    status, value = call("/tasks", "POST", {"operation": "reload", "targets": [{"host_id": host["host_id"]} for host in hosts]}, space="wksp_unrelated_e2e")
    assert status == 404, value
    record("target hosts cannot be relabeled as another workspace")
    query = "?" + urlencode({"input": "mem", "file_name": "deployment-token-e2e.conf"})
    content = '[[inputs.mem]]\n  interval = "2s"\n[inputs.mem.tags]\n  e2e_generation = "real-console-deployment-token"\n'
    for operation in ("create", "update", "delete"):
        targets = []
        if operation != "create":
            for host in hosts:
                status, value = call("/hosts/" + host["host_id"] + "/collector-config" + query)
                assert status == 200, value
                targets.append({"host_id": host["host_id"], "revision": value["content"]["revision"]})
        if operation == "update":
            content = content.replace('"2s"', '"3s"')
        task, results = submit(operation, content, targets)
        for host in hosts:
            status, value = call("/hosts/" + host["host_id"] + "/collector-config" + query)
            path = Path(env["nodes"][host["host_name"]]["root"]) / "agent/conf.d/mem/deployment-token-e2e.conf"
            if operation == "delete":
                assert status == 404 and not path.exists(), value
            else:
                assert status == 200 and value["content"]["content"] == content, value
                assert value["content"]["revision"] == hashlib.sha256(content.encode()).hexdigest()
                assert path.read_text() == content
        record("batch " + operation + " and reload verified on disk and through API", task=task, results=results)
    database = Path(env["root"]) / "dca/dca.sqlite"
    assert token.encode() not in database.read_bytes()
    with sqlite3.connect(database) as connection:
        for task in tasks:
            row = connection.execute("SELECT workspace,credential,subject FROM openapi_tasks WHERE id=?", (task,)).fetchone()
            assert row == (workspace, "deployment", "deployment"), row
    record("task audit identifies deployment credential without storing its secret")
    report = {"passed": True, "steps": steps, "task_ids": tasks, "workspace": workspace,
              "real_browser_authentication": env["real_browser_authentication"], "openapi_authentication": "deployment token",
              "dataway": env["dataway"], "root": env["root"]}
    report_path = Path(env["root"]) / "deployment-token-report.json"
    report_path.write_text(json.dumps(report, ensure_ascii=False, indent=2))
    print("Report: " + str(report_path), flush=True)


if __name__ == "__main__":
    main()
