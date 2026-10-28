"""Assert real DCA HTTP/WebSocket/file/runtime behavior in the local E2E harness."""

import argparse
import hashlib
import json
import re
import time
import urllib.error
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path


parser = argparse.ArgumentParser()
parser.add_argument("--root", type=Path, required=True)
parser.add_argument("--phase", choices=["metric42", "saved84", "metric84", "deleted", "api", "cleanup", "host"], required=True)
args = parser.parse_args()
root = args.root.resolve()
assert root.name.startswith("snmp-e2e-run-") and (root / "agent/conf.d/datakit.conf").is_file(), "Not an E2E run directory"
profiles = root / "agent/conf.d/snmp/extra_profiles"
results = []


def record(name, details=None):
    result = {"name": name, "passed": True, "details": details, "at": time.time()}
    results.append(result)
    print("PASS", name, json.dumps(details, ensure_ascii=False) if details is not None else "", flush=True)


def request(method, path, body=None, role="manager", workspace="wksp_snmp_e2e"):
    data = None if body is None else json.dumps(body).encode()
    headers = {"Cookie": f"front_token=e2e-{role}; workspace_uuid={workspace}", "Content-Type": "application/json"}
    req = urllib.request.Request("http://127.0.0.1:4320" + path, data=data, headers=headers, method=method)
    try:
        response = urllib.request.urlopen(req, timeout=20)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return json.load(response)


host = request("GET", "/api/datakit/list")["content"]["data"][0]
assert host["alive"] and (args.phase == "host" or host["host_name"] == "snmp-e2e-host")
base = "/api/datakit/snmp/profiles"
suffix = "?datakit_id=" + urllib.parse.quote(host["id"])


def change(operation, name, content="", revision="", new=False, category="custom", role="manager"):
    path = base + ("/validate" if operation == "validate" else "") + suffix
    return request("DELETE" if operation == "delete" else "POST", path,
                   {"fileName": name, "category": category, "content": content, "revision": revision, "isNew": new}, role=role)


def read(name):
    query = urllib.parse.urlencode({"datakit_id": host["id"], "fileName": name, "category": "custom"})
    response = request("GET", base + "/detail?" + query)
    assert response["success"], response
    return response["content"]


def metric_lines():
    if not (root / "uploads.log").exists():
        return []
    return [line for line in (root / "uploads.log").read_text(errors="replace").splitlines()
            if "e2e_profile_metric=" in line]


def await_metric(value):
    deadline = time.monotonic() + 30
    pattern = re.compile(r"e2e_profile_metric=" + str(value) + r"(?:i|u)?(?:[, ])")
    while time.monotonic() < deadline:
        lines = metric_lines()
        if lines and pattern.search(lines[-1]):
            record("runtime metric value", {"value": value, "line": lines[-1]})
            return
        time.sleep(0.5)
    raise AssertionError(f"Expected runtime metric {value}; latest={metric_lines()[-2:]}")


def api_checks():
    listing = request("GET", base + suffix)
    assert listing["success"] and any(p["category"] == "builtin" for p in listing["content"])
    record("HTTP → DCA → real WebSocket → DataKit list")
    valid = "sysobjectid: '1.3.6.1.4.1.987654320.*'\ndevice: {vendor: E2E_API}\n"
    name = "e2e-api.yaml"
    for category, filename, content, expected in [
        ("builtin", "generic-router.yaml", valid, "snmp.profile.params.invalid"),
        ("custom", "../escape.yaml", valid, "snmp.profile.path.invalid"),
        ("custom", "bad.yml", valid, "snmp.profile.path.invalid"),
        ("custom", "invalid.yaml", "sysobjectid: [", "snmp.profile.validation.failed"),
        ("custom", "unknown.yaml", valid + "unknown_field: true", "snmp.profile.validation.failed"),
        ("custom", "missing.yaml", valid + "extends: [does-not-exist.yaml]", "snmp.profile.validation.failed"),
    ]:
        response = change("save", filename, content, new=True, category=category)
        assert not response["success"] and response["errorCode"] == expected, response
        record("reject " + filename + " / " + category, response["code"])
    assert not (root / "agent/conf.d/snmp/escape.yaml").exists()
    response = change("validate", name, valid, new=True)
    assert response["success"] and not (profiles / name).exists(), response
    record("validate has no filesystem side effect")
    response = change("save", name, valid, new=True)
    assert response["success"], response
    revision = response["content"]["revision"]
    assert (profiles / name).read_text() == valid
    assert revision == hashlib.sha256((profiles / name).read_bytes()).hexdigest()
    record("save writes exact bytes and SHA-256 revision")
    assert read(name)["content"] == valid
    assert not change("save", name, valid + "# overwrite\n", new=True)["success"]
    record("duplicate creation cannot overwrite")
    assert change("save", name, valid, revision="stale")["code"] == 409
    assert change("delete", name, revision="stale")["code"] == 409
    record("stale update and delete are rejected")
    viewer_read = request("GET", base + suffix, role="viewer")
    assert viewer_read["success"]
    assert change("save", name, valid, revision=revision, role="viewer")["code"] == 403
    assert change("delete", name, revision=revision, role="viewer")["code"] == 403
    record("viewer reads allowed; writes and deletes denied")
    scope = request("GET", base + suffix, workspace="wksp_different")
    assert not scope["success"], scope
    record("workspace boundary enforced")
    template = "_e2e_api_base.yaml"
    child = "e2e-api-child.yaml"
    response = change("save", template, "device: {vendor: E2E_TEMPLATE}\n", new=True)
    assert response["success"], response
    template_revision = response["content"]["revision"]
    response = change("save", child, valid.replace("987654320", "987654319") + "extends: [_e2e_api_base.yaml]\n", new=True)
    assert response["success"], response
    assert not change("delete", template, revision=template_revision)["success"]
    record("referenced template cannot be deleted")
    assert change("delete", child, revision=read(child)["revision"])["success"]
    assert change("delete", template, revision=template_revision)["success"]
    assert change("delete", name, revision=revision)["success"]
    record("delete removes real custom files")
    # Two simultaneous requests must not both commit the same sysObjectID.
    with ThreadPoolExecutor(max_workers=2) as pool:
        responses = list(pool.map(lambda n: change("save", n, valid, new=True), ["e2e-race-a.yaml", "e2e-race-b.yaml"]))
    assert sum(bool(r["success"]) for r in responses) == 1, responses
    record("concurrent duplicate sysObjectID creation serialized")
    for filename in ["e2e-race-a.yaml", "e2e-race-b.yaml"]:
        if (profiles / filename).exists():
            assert change("delete", filename, revision=read(filename)["revision"])["success"]


try:
    if args.phase == "api":
        api_checks()
    elif args.phase == "host":
        assert not metric_lines(), "Use a fresh host-channel run directory"
        record("host channel baseline has no custom metrics")
        content = Path(__file__).with_name("profile.yaml").read_text()
        name = "e2e-browser.yaml"
        response = change("save", name, content, new=True)
        assert response["success"], response
        assert (profiles / name).read_text() == content
        record("upgrader WebSocket saves real profile file")
        assert not metric_lines(), "Save unexpectedly applied the profile"
        response = request("PUT", "/api/datakit/reload" + suffix)
        assert response["success"], response
        record("upgrader forwarded reload to DataKit HTTP API")
        await_metric(42)
        updated = content.replace("987654321.1.0", "987654321.2.0")
        assert change("save", name, updated, revision=read(name)["revision"])["success"]
        assert "e2e_profile_metric=42" in metric_lines()[-1]
        record("host channel save preserves running metric value")
        assert request("PUT", "/api/datakit/reload" + suffix)["success"]
        await_metric(84)
        assert change("delete", name, revision=read(name)["revision"])["success"]
        assert request("PUT", "/api/datakit/reload" + suffix)["success"]
        time.sleep(15)
        count = len(metric_lines())
        time.sleep(12)
        assert len(metric_lines()) == count and not (profiles / name).exists()
        record("host channel delete and reload stop custom metrics", count)
    elif args.phase == "cleanup":
        for name in ["_base.yaml", "_e2e-import.yaml"]:
            if (profiles / name).exists():
                assert change("delete", name, revision=read(name)["revision"])["success"]
        assert not list(profiles.glob("*.yaml")), "Unexpected custom files remain"
        record("all E2E custom files removed through DCA")
        builtin = root / "agent/conf.d/snmp/profiles/_base.yaml"
        source = Path(__file__).resolve().parents[3] / "internal/plugins/inputs/snmp/snmprefiles/profiles/_base.yaml"
        assert builtin.read_bytes() == source.read_bytes(), "Built-in file was modified"
        record("built-in template content preserved")
        response = request("PUT", "/api/datakit/reload" + suffix)
        assert response["success"], response
        record("final cleanup reload completed")
    elif args.phase == "saved84":
        content = (profiles / "e2e-browser.yaml").read_text()
        assert "987654321.2.0" in content
        lines = metric_lines()
        assert lines and "e2e_profile_metric=42" in lines[-1]
        assert not any("e2e_profile_metric=84" in line for line in lines)
        record("save does not mutate running collector", {"saved_oid": "987654321.2.0", "runtime": lines[-1]})
    elif args.phase == "deleted":
        assert not (profiles / "e2e-browser.yaml").exists()
        before = len(metric_lines())
        time.sleep(15)  # Drain one compaction period after the reload.
        after = len(metric_lines())
        time.sleep(12)
        assert len(metric_lines()) == after, "Deleted profile is still collecting"
        record("deleted profile stops emitting after reload", {"before_drain": before, "after_drain": after})
    else:
        value = 42 if args.phase == "metric42" else 84
        await_metric(value)
        oid = "987654321.1.0" if value == 42 else "987654321.2.0"
        assert oid in (root / "snmp-requests.jsonl").read_text()
        record("collector queried actual UDP device", oid)
finally:
    path = root / "assertions.jsonl"
    with path.open("a", encoding="utf-8") as output:
        for result in results:
            output.write(json.dumps(result, ensure_ascii=False) + "\n")
