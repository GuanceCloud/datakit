#!/usr/bin/env python3
"""Verify built-in templates can seed custom profiles on three real DKs."""

import argparse
import hashlib
import json
from urllib.parse import urlencode

from simulate import Scenario
from verify_batch_profiles import ProfileChecks


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    s = Scenario(args.binary)
    error = None
    print("E2E root: " + str(s.root), flush=True)
    try:
        s.start()
        checks = ProfileChecks(s)
        hashes, contents = {}, {}
        for node in s.nodes.values():
            status, response = s.api("/hosts/" + node["host_id"] + "/snmp-profiles")
            assert status == 200, response
            catalog = response["content"]
            assert len(catalog["templates"]) > 200, catalog
            assert all(name in catalog["templates"] for name in ("cisco.yaml", "huawei.yaml", "generic-router.yaml"))
            assert all(name not in catalog["files"] for name in catalog["templates"])
            for file in ("cisco.yaml", "huawei.yaml", "generic-router.yaml"):
                query = urlencode({"file_name": file, "category": "builtin"})
                status, response = s.api("/hosts/" + node["host_id"] + "/snmp-profile?" + query)
                assert status == 200, response
                actual = (node["root"] / "agent/conf.d/snmp/profiles" / file).read_text()
                assert response["content"]["content"] == actual
                assert response["content"]["revision"] == hashlib.sha256(actual.encode()).hexdigest()
                if file == "generic-router.yaml":
                    contents[node["name"]] = actual
                    hashes[node["name"]] = response["content"]["revision"]
            s.record(node["name"] + " built-in template catalog and three YAML bodies verified", count=len(catalog["templates"]))
        task, results = checks.submit("create", "generic-router.yaml", contents["node-1"])
        checks.assert_all(results)
        for node in s.nodes.values():
            assert checks.read(node, "generic-router.yaml")["content"] == contents["node-1"]
            assert (node["root"] / "agent/conf.d/snmp/profiles/generic-router.yaml").read_text() == contents[node["name"]]
        s.record("built-in template copied to custom files on three hosts", task=task, results=results)
        task, results = checks.submit("delete", "generic-router.yaml", apply="reload")
        checks.assert_all(results)
        for node in s.nodes.values():
            assert not checks.path(node, "generic-router.yaml").exists()
            original = node["root"] / "agent/conf.d/snmp/profiles/generic-router.yaml"
            assert hashlib.sha256(original.read_bytes()).hexdigest() == hashes[node["name"]]
        s.record("custom overrides deleted; original built-in YAML unchanged", task=task, results=results, builtin_revisions=hashes)
    except Exception as exception:
        error = f"{type(exception).__name__}: {exception}"
        print("FAIL " + error, flush=True)
    finally:
        s.close()
    report = {"passed": error is None, "error": error, "nodes": 3, "steps": s.steps, "task_ids": s.tasks, "root": str(s.root)}
    path = s.root / "profile-template-report.json"
    path.write_text(json.dumps(report, ensure_ascii=False, indent=2))
    print("Report: " + str(path), flush=True)
    return 1 if error else 0


if __name__ == "__main__":
    raise SystemExit(main())
