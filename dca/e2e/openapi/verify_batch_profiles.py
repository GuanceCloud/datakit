#!/usr/bin/env python3
"""Exercise persisted SNMP YAML batch tasks through production DCA and DK."""

import argparse
import hashlib
import json
import time
from urllib.parse import urlencode

from simulate import Scenario, request


class ProfileChecks:
    def __init__(self, scenario):
        self.s = scenario
        self.targets = [{"host_id": n["host_id"]} for n in scenario.nodes.values()]

    def path(self, node, file):
        return node["root"] / "agent/conf.d/snmp/extra_profiles" / file

    def read(self, node, file):
        status, response = self.s.api("/hosts/" + node["host_id"] + "/snmp-profile?" + urlencode({"file_name": file}))
        assert status == 200, response
        content = response["content"]
        assert content["content"] == self.path(node, file).read_text()
        assert content["revision"] == hashlib.sha256(content["content"].encode()).hexdigest()
        return content

    def revisions(self, file, nodes=None):
        return [{"host_id": node["host_id"], "revision": self.read(node, file)["revision"]} for node in (nodes or self.s.nodes.values())]

    def payload(self, operation, file, content="", targets=None, apply="save"):
        value = {"resource": "snmp_profile", "operation": operation, "input": "snmp", "file_name": file, "apply": apply,
                 "targets": targets or (self.targets if operation == "create" else self.revisions(file))}
        if operation != "delete":
            value["content"] = content
        return value

    def submit(self, operation, file, content="", **options):
        task, results, _ = self.s.submit(self.payload(operation, file, content, **options))
        info = self.s.api("/tasks/" + task)[1]["content"]
        assert info["resource"] == "snmp_profile" and info["file_name"] == file, info
        assert "content" not in info and "request" not in info["task"]
        assert sum(c["count"] for c in info["counts"]) == len(results)
        return task, results

    def assert_all(self, results, state="succeeded"):
        assert all(row["state"] == state for row in results.values()), results

    def backups(self, file, original, nodes=None):
        evidence = {}
        for node in (nodes or self.s.nodes.values()):
            paths = list((node["root"] / "agent/data/dca/snmp-profile-backups").glob(file + "-*.bak"))
            matches = [str(p) for p in paths if p.read_text() == original]
            assert matches, (node["name"], "backup missing", file)
            assert all(p.stat().st_mode & 0o777 == 0o600 for p in paths)
            evidence[node["name"]] = matches
        return evidence

    def run(self):
        # Keep real SNMP collectors running, with no network discovery or device
        # targets. Reload exercises native profile-cache initialization safely.
        config = '[[inputs.snmp]]\n  auto_discovery = []\n  specific_devices = []\n  workers = 1\n  snmp_version = 2\n  v2_community_string = "local-e2e"\n'
        task, results, _ = self.s.submit({"operation": "create", "input": "snmp", "file_name": "batch-profile-e2e.conf", "content": config, "apply": "reload", "targets": self.targets})
        self.assert_all(results)
        self.s.record("three real SNMP collectors initialized without external device traffic", task=task)
        file = "batch-router.yaml"
        original = 'extends: [generic-router.yaml]\nsysobjectid: "1.3.6.1.4.1.9876543888.*"\ndevice: {vendor: batch-original}\n'
        task, results = self.submit("create", file, original)
        self.assert_all(results)
        for node in self.s.nodes.values():
            assert self.read(node, file)["content"] == original
            status, catalog = self.s.api("/hosts/" + node["host_id"] + "/snmp-profiles")
            assert status == 200 and file in catalog["content"]["files"], catalog
            assert "generic-router.yaml" not in catalog["content"]["files"]
        self.s.record("profile batch create and catalog/read-back/SHA-256 on three nodes", task=task, results=results)
        updated = original.replace("batch-original", "batch-updated")
        task, results = self.submit("update", file, updated, apply="reload")
        self.assert_all(results)
        for node in self.s.nodes.values():
            assert self.read(node, file)["content"] == updated
            stats = request(node["url"] + "/v1/dca/stat")[1]["content"]
            assert stats["enabled_input_list"]["snmp"]["instances"] == 1
        self.s.record("profile batch update/reload and original backups", task=task, backups=self.backups(file, original), results=results)
        task, results = self.submit("create", file, original)
        assert all(r["error_code"] == "snmp.profile.exists" for r in results.values()), results
        for node in self.s.nodes.values():
            assert self.read(node, file)["content"] == updated
        self.s.record("duplicate profile creation never overwrites custom files", task=task)
        targets = self.revisions(file)
        node3 = self.s.nodes["node-3"]
        self.path(node3, file).write_text(updated + "\n# local edit must survive\n")
        changed = updated.replace("batch-updated", "batch-newer")
        task, results = self.submit("update", file, changed, targets=targets, apply="reload")
        assert results[node3["host_id"]]["error_code"] == "snmp.profile.conflict", results
        assert all(r["state"] == "succeeded" for host, r in results.items() if host != node3["host_id"])
        assert "local edit must survive" in self.path(node3, file).read_text()
        self.s.record("one stale profile revision fails while other hosts finish", task=task, results=results)
        task, results = self.submit("update", file, changed, targets=self.revisions(file, [node3]), apply="reload")
        self.assert_all(results)
        self.s.record("refresh revision and repair the failed profile host", task=task)
        targets = self.revisions(file)
        self.path(node3, file).unlink()
        task, results = self.submit("delete", file, targets=targets, apply="reload")
        assert results[node3["host_id"]]["error_code"] == "snmp.profile.not_found", results
        assert all(r["state"] == "succeeded" for host, r in results.items() if host != node3["host_id"])
        assert all(not self.path(node, file).exists() for node in self.s.nodes.values())
        self.s.record("missing profile fails only that host; other deletes and reloads continue", task=task,
                      backups=self.backups(file, changed, [self.s.nodes["node-1"], self.s.nodes["node-2"]]), results=results)

        base = "_batch-template.yaml"
        task, results = self.submit("create", base, "device: {vendor: inherited}\n")
        self.assert_all(results)
        child = "batch-dependent.yaml"
        child_content = 'extends: [_batch-template.yaml]\nsysobjectid: "1.3.6.1.4.1.9876543777.*"\n'
        task, results = self.submit("create", child, child_content, targets=[{"host_id": node3["host_id"]}])
        self.assert_all(results)
        for node in self.s.nodes.values():
            status, response = self.s.api("/hosts/" + node["host_id"] + "/snmp-profile/validate", "POST", {"operation": "delete", "file_name": base})
            assert status == (400 if node == node3 else 200), response
            assert self.path(node, base).exists(), "precheck must never delete a file"
        self.s.record("per-host delete precheck blocks only the host with an inherited dependency")
        task, results = self.submit("delete", base, apply="reload")
        assert results[node3["host_id"]]["error_code"] == "snmp.profile.validation.failed", results
        assert self.path(node3, base).exists()
        assert all(r["state"] == "succeeded" for host, r in results.items() if host != node3["host_id"])
        self.s.record("execution rechecks dependencies and protects referenced template", task=task, results=results)
        task, results = self.submit("delete", child, targets=self.revisions(child, [node3]))
        self.assert_all(results)
        task, results = self.submit("delete", base, targets=self.revisions(base, [node3]), apply="reload")
        self.assert_all(results)
        self.s.record("later profile batches still run and clean up dependent files", task=task)
        for name in ("../escape.yaml", "router.conf"):
            status, response = self.s.api("/tasks", "POST", self.payload("create", name, original), idem="invalid-" + name)
            assert status == 400, response
        status, response = self.s.api("/tasks", "POST", self.payload("create", "invalid.yaml", "extends: [broken"), idem="invalid-yaml")
        assert status == 400, response
        self.s.record("unsafe filenames and invalid YAML rejected before queueing")
        for node in self.s.nodes.values():
            for name in (file, base, child):
                assert not self.path(node, name).exists()
        self.s.record("all temporary profile YAML files removed; built-in profiles untouched")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    scenario = Scenario(args.binary)
    started, error = time.time(), None
    print("E2E root: " + str(scenario.root), flush=True)
    try:
        scenario.start()
        ProfileChecks(scenario).run()
    except Exception as exception:
        error = f"{type(exception).__name__}: {exception}"
        print("FAIL " + error, flush=True)
    finally:
        scenario.close()
    report = {"passed": error is None, "error": error, "nodes": 3, "steps": scenario.steps, "task_ids": scenario.tasks,
              "elapsed_seconds": round(time.time() - started, 1), "root": str(scenario.root),
              "real_components": ["DCA persisted queue", "DK SNMP profiles/validators/backups/cache reload", "upgrader websocket"],
              "fixtures": ["Guance authentication", "Dataway receiver", "subprocess service manager"],
              "not_covered": ["physical SNMP devices"]}
    path = scenario.root / "batch-profile-report.json"
    path.write_text(json.dumps(report, indent=2, ensure_ascii=False))
    print("Report: " + str(path), flush=True)
    return 1 if error else 0


if __name__ == "__main__":
    raise SystemExit(main())
