#!/usr/bin/env python3
"""Verify collector CRUD and SNMP profile management against real local DKs."""

import argparse
import hashlib
from http.cookiejar import CookieJar
import json
from pathlib import Path
import re
import sqlite3
import time
from urllib.parse import urlencode
from urllib.request import HTTPCookieProcessor, Request, build_opener

from simulate import Scenario, request


class CollectorChecks:
    def __init__(self, scenario):
        self.s = scenario
        self.browser = build_opener(HTTPCookieProcessor(CookieJar()))
        self.browser.open(scenario.base + "/sso/login?code=manager", timeout=15).close()
        with sqlite3.connect(scenario.root / "dca/dca.sqlite") as db:
            self.ids = dict(db.execute("SELECT conn_id,id FROM datakit"))

    def browser_api(self, path, method="GET", body=None):
        req = Request(self.s.base + path, method=method,
                      data=json.dumps(body).encode() if body is not None else None,
                      headers={"Content-Type": "application/json", "Origin": self.s.base})
        with self.browser.open(req, timeout=45) as response:
            return json.load(response)

    def config(self, node, collector, filename):
        query = urlencode({"input": collector, "file_name": filename})
        status, response = self.s.api("/hosts/" + node["host_id"] + "/collector-config?" + query)
        assert status == 200, response
        return response["content"]

    def targets(self, collector, filename):
        return [{"host_id": node["host_id"], "revision": self.config(node, collector, filename)["revision"]}
                for node in self.s.nodes.values()]

    def active(self, node, collector):
        status, response = request(node["url"] + "/v1/dca/stat")
        assert status == 200
        return response["content"]["enabled_input_list"].get(collector, {}).get("instances", 0)

    def content(self, collector, generation, interval="1s"):
        options = '  percpu = false\n  enable_temperature = false\n' if collector == "cpu" else ""
        if collector == "disk":
            options = '  only_physical_device = false\n  ignore_fstypes = "^$"\n'
        return (f'[[inputs.{collector}]]\n  interval = "{interval}"\n' + options +
                f'[inputs.{collector}.tags]\n  e2e_generation = "{generation}"\n')

    def assert_files(self, collector, filename, content):
        revisions = {}
        for name, node in self.s.nodes.items():
            path = node["root"] / "agent/conf.d" / collector / filename
            assert path.read_text() == content, path
            detail = self.config(node, collector, filename)
            expected = hashlib.sha256(content.encode()).hexdigest()
            assert detail["content"] == content and detail["revision"] == expected, detail
            revisions[name] = expected
        return revisions

    def assert_metrics(self, collector, generation):
        def uploaded():
            lines = (self.s.root / "uploads.log").read_text().splitlines()
            found = set()
            for line in lines:
                if not line.startswith(collector + ",") or "e2e_generation=" + generation not in line:
                    continue
                match = re.search(r"(?:^|,)e2e_node=([^, ]+)", line)
                if match:
                    found.add(match[1])
            return found == set(self.s.nodes)
        self.s.wait(uploaded, collector + " uploaded tagged measurements " + generation, timeout=90)

    def assert_backups(self, collector, content):
        evidence = {}
        for name, node in self.s.nodes.items():
            files = list((node["root"] / "agent/data/dca/config-backups").glob(collector + "-*.bak"))
            matches = [str(path) for path in files if path.read_text() == content]
            assert matches, (name, collector, "expected backup content missing")
            evidence[name] = matches
        return evidence

    def run_collector(self, collector):
        filename = "verified-" + collector + ".conf"
        created = self.content(collector, collector + "-created")
        payload = {"operation": "create", "input": collector, "file_name": filename, "content": created,
                   "apply": "save", "targets": [{"host_id": n["host_id"]} for n in self.s.nodes.values()]}
        task, results, _ = self.s.submit(payload)
        assert all(row["state"] == "succeeded" for row in results.values()), results
        revisions = self.assert_files(collector, filename, created)
        assert all(self.active(node, collector) == 0 for node in self.s.nodes.values())
        self.s.record(collector + " batch create: file/read-back/revision/save-only", task=task, revisions=revisions, results=results)

        task, results, _ = self.s.submit({"operation": "reload", "targets": payload["targets"]})
        assert all(row["state"] == "succeeded" for row in results.values()), results
        self.assert_metrics(collector, collector + "-created")
        assert all(self.active(node, collector) == 1 for node in self.s.nodes.values())
        self.s.record(collector + " reload starts real collection on three nodes", task=task)

        task, results, _ = self.s.submit(payload)
        assert all(row["error_code"] == "collector.config.exists" for row in results.values()), results
        self.assert_files(collector, filename, created)
        self.s.record(collector + " duplicate create rejected without overwrite", task=task)

        changed = self.content(collector, collector + "-updated", "2s")
        old_pids = {name: node["agent"].pid for name, node in self.s.nodes.items()}
        task, results, _ = self.s.submit({**payload, "operation": "update", "content": changed,
                                        "targets": self.targets(collector, filename), "apply": "restart" if collector == "cpu" else "reload"})
        assert all(row["state"] == "succeeded" for row in results.values()), results
        self.assert_files(collector, filename, changed)
        backups = self.assert_backups(collector, created)
        self.assert_metrics(collector, collector + "-updated")
        if collector == "cpu":
            assert all(node["agent"].pid != old_pids[name] for name, node in self.s.nodes.items())
        self.s.record(collector + " batch update: backup/read-back/new metrics", task=task, results=results, backups=backups)

        if collector == "mem":
            targets = self.targets(collector, filename)
            last = self.s.nodes["node-3"]
            local = last["root"] / "agent/conf.d" / collector / filename
            local.write_text(changed + "\n# preserved local edit\n")
            conflict_content = self.content(collector, "mem-conflict-repaired", "2s")
            task, results, _ = self.s.submit({**payload, "operation": "update", "content": conflict_content,
                                            "targets": targets, "apply": "reload"})
            assert results[last["host_id"]]["error_code"] == "collector.config.conflict", results
            assert all(row["state"] == "succeeded" for host, row in results.items() if host != last["host_id"])
            assert "preserved local edit" in local.read_text()
            self.s.record("mem stale revision preserves one host and completes other hosts", task=task, results=results)
            task, results, _ = self.s.submit({**payload, "operation": "update", "content": conflict_content,
                                            "targets": [{"host_id": last["host_id"], "revision": self.config(last, collector, filename)["revision"]}], "apply": "reload"})
            assert results[last["host_id"]]["state"] == "succeeded", results
            self.assert_files(collector, filename, conflict_content)
            self.assert_metrics(collector, "mem-conflict-repaired")
            self.s.record("mem refreshed revision repairs only the failed host", task=task)
            changed = conflict_content

        task, results, _ = self.s.submit({"operation": "delete", "input": collector, "file_name": filename,
                                        "targets": self.targets(collector, filename), "apply": "reload"})
        assert all(row["state"] == "succeeded" for row in results.values()), results
        self.s.wait(lambda: all(self.active(n, collector) == 0 for n in self.s.nodes.values()), collector + " stopped after deletion")
        for node in self.s.nodes.values():
            assert not (node["root"] / "agent/conf.d" / collector / filename).exists()
            query = urlencode({"input": collector, "file_name": filename})
            assert self.s.api("/hosts/" + node["host_id"] + "/collector-config?" + query)[0] == 404
        backups = self.assert_backups(collector, changed)
        self.s.record(collector + " batch delete: file absent/404/backup/collector stopped", task=task, results=results, backups=backups)

    def profile_api(self, node, suffix="", method="GET", body=None, **query):
        query["datakit_id"] = self.ids[node["host_id"]]
        return self.browser_api("/api/datakit/snmp/profiles" + suffix + "?" + urlencode(query), method, body)

    def run_profiles(self):
        name = "e2e-vendor-router.yaml"
        for index, (node_name, node) in enumerate(self.s.nodes.items()):
            original = f"extends: [generic-router.yaml]\nsysobjectid: '1.3.6.1.4.1.98765432{index}.*'\ndevice: {{vendor: e2e-original}}\n"
            param = {"fileName": name, "category": "custom", "content": original, "isNew": True}
            path = node["root"] / "agent/conf.d/snmp/extra_profiles" / name
            response = self.profile_api(node, "/validate", "POST", param)
            assert response["success"], response
            assert not path.exists(), "validation must not write a profile"
            response = self.profile_api(node, method="POST", body=param)
            assert response["success"], response
            revision = response["content"]["revision"]
            assert path.read_text() == original
            assert revision == hashlib.sha256(original.encode()).hexdigest()
            detail = self.profile_api(node, "/detail", fileName=name, category="custom")
            assert detail["success"] and detail["content"]["content"] == original, detail
            duplicate = self.profile_api(node, method="POST", body=param)
            assert not duplicate["success"] and duplicate["errorCode"] == "snmp.profile.exists", duplicate
            changed = original.replace("e2e-original", "e2e-updated")
            update = {**param, "isNew": False, "revision": revision, "content": changed}
            response = self.profile_api(node, method="POST", body=update)
            assert response["success"], response
            assert path.read_text() == changed
            for method in ("POST", "DELETE"):
                stale = self.profile_api(node, method=method, body=update)
                assert not stale["success"] and stale["errorCode"] == "snmp.profile.conflict", stale
                assert path.read_text() == changed
            update["revision"] = response["content"]["revision"]
            listing = self.profile_api(node)
            assert any(p["fileName"] == name and p["category"] == "custom" for p in listing["content"]), listing
            builtin = next(p for p in listing["content"] if p["category"] == "builtin")
            denied = self.profile_api(node, method="POST", body={**update, "category": "builtin", "fileName": builtin["fileName"]})
            assert not denied["success"], denied
            invalid = self.profile_api(node, "/validate", "POST", {**param, "content": "extends: [definitely-absent.yaml]\nsysobjectid: '1.3.6.1.4.1.987654321.*'\n"})
            assert not invalid["success"] and invalid["errorCode"] == "snmp.profile.validation.failed", invalid
            bad_yaml = self.profile_api(node, "/validate", "POST", {**param, "content": "extends: [broken"})
            assert not bad_yaml["success"], bad_yaml
            escape = self.profile_api(node, method="POST", body={**param, "fileName": "../outside.yaml"})
            assert not escape["success"] and escape["errorCode"] == "snmp.profile.path.invalid", escape
            before_pid = node["agent"].pid
            reloaded = self.browser_api("/api/datakit/reload?" + urlencode({"datakit_id": self.ids[node["host_id"]]}), "PUT")
            assert reloaded["success"], reloaded
            assert node["agent"].pid == before_pid
            self.s.record(node_name + " SNMP profile validate/create/read/update/conflict/reload", revision=update["revision"], path=str(path), inherited="generic-router.yaml", builtin_readonly=True, invalid_yaml_rejected=True, missing_inheritance_rejected=True, path_escape_rejected=True)
            removed = self.profile_api(node, method="DELETE", body=update)
            assert removed["success"] and not path.exists(), removed
            listing = self.profile_api(node)
            assert all(p["fileName"] != name or p["category"] != "custom" for p in listing["content"])
            self.s.record(node_name + " SNMP profile delete confirmed on disk and list")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    scenario = Scenario(args.binary)
    print("E2E root: " + str(scenario.root), flush=True)
    started = time.time()
    error = None
    try:
        scenario.start()
        checks = CollectorChecks(scenario)
        for collector in ("cpu", "mem", "disk"):
            checks.run_collector(collector)
        checks.run_profiles()
    except Exception as exception:
        error = f"{type(exception).__name__}: {exception}"
        print("FAIL " + error, flush=True)
    finally:
        scenario.close()
    report = {"passed": error is None, "error": error, "elapsed_seconds": round(time.time() - started, 1),
              "nodes": 3, "steps": scenario.steps, "task_ids": scenario.tasks, "root": str(scenario.root),
              "scope": {"real": ["DCA", "DK CPU/mem/disk collectors", "upgrader", "SNMP YAML validators and file handlers"],
                        "fixtures": ["Guance authentication", "Dataway receiver", "owned subprocess service manager"],
                        "not_covered": ["physical SNMP device polling", "batch YAML profile API (not implemented)"]}}
    (scenario.root / "collector-report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2))
    print("Report: " + str(scenario.root / "collector-report.json"), flush=True)
    return 1 if error else 0


if __name__ == "__main__":
    raise SystemExit(main())
