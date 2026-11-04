#!/usr/bin/env python3
"""Call DCA OpenAPI with a deployment token; never print or persist that token."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import sys
import tempfile
import time
from urllib.error import HTTPError
from urllib.parse import quote, urlencode, urlsplit
from urllib.request import build_opener, HTTPRedirectHandler, Request
import uuid


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def load_submission(args):
    if not args.request_file or not args.request_file.exists():
        return None
    saved = json.loads(args.request_file.read_text(encoding="utf-8"))
    if saved.get("version") != 1 or saved.get("url") != args.url.rstrip("/"):
        raise RuntimeError("saved request belongs to a different DCA origin or has an invalid format")
    payload = saved["request"]
    if not saved.get("workspace") or not saved.get("idempotency_key") or not isinstance(payload, dict):
        raise RuntimeError("saved request is incomplete")
    requested_workspace = args.workspace or os.environ.get("DCA_WORKSPACE_UUID")
    if requested_workspace and requested_workspace != saved["workspace"]:
        raise RuntimeError("saved request belongs to a different workspace")
    if args.idempotency_key and args.idempotency_key != saved["idempotency_key"]:
        raise RuntimeError("saved request uses a different idempotency key")
    for supplied, name in ((args.operation, "operation"), (args.input, "input"),
                           (args.file_name, "file_name"), (args.apply, "apply")):
        if supplied is not None and supplied != payload.get(name):
            raise RuntimeError("arguments differ from the saved request; use a new request file for a new operation")
    if args.host_id is not None and args.host_id != [target["host_id"] for target in payload["targets"]]:
        raise RuntimeError("targets differ from the saved request")
    if args.content and args.content.read_text(encoding="utf-8") != payload.get("content"):
        raise RuntimeError("content differs from the saved request")
    return saved


def save_submission(path, saved):
    # Store the original revisions and content before dispatch. A retry must
    # replay this request even if the first mutation changed/deleted the file.
    if path is None:
        descriptor, name = tempfile.mkstemp(prefix="dca-openapi-request-", suffix=".json")
        path = Path(name)
    else:
        descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        with os.fdopen(descriptor, "w", encoding="utf-8") as stream:
            json.dump(saved, stream, ensure_ascii=False)
            stream.flush()
            os.fsync(stream.fileno())
    except BaseException:
        path.unlink(missing_ok=True)
        raise
    return path.resolve()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", required=True, help="DCA HTTPS origin")
    parser.add_argument("--operation", choices=("create", "update", "delete", "reload", "restart"))
    parser.add_argument("--list-workspaces", action="store_true", help="list workspaces connected to this DCA")
    parser.add_argument("--workspace", help="workspace UUID; optional when exactly one workspace is connected")
    parser.add_argument("--host-id", action="append")
    parser.add_argument("--input")
    parser.add_argument("--file-name")
    parser.add_argument("--content", type=Path, help="local TOML file for create/update")
    parser.add_argument("--apply", choices=("save", "reload", "restart"), default=None)
    parser.add_argument("--idempotency-key", default=None, help="submission key; retries also require the original --request-file")
    parser.add_argument("--request-file", type=Path, help="save/replay the complete original request; contains configuration, never the deployment token")
    parser.add_argument("--wait", action="store_true")
    args = parser.parse_args()
    origin = urlsplit(args.url)
    if origin.scheme != "https" or not origin.netloc or origin.username is not None or origin.path not in ("", "/") or origin.query or origin.fragment:
        parser.error("--url must be an HTTPS origin")
    key = os.environ.get("DCA_OPENAPI_TOKEN")
    workspace = args.workspace or os.environ.get("DCA_WORKSPACE_UUID")
    if not key:
        parser.error("set DCA_OPENAPI_TOKEN to this DCA deployment credential")
    saved = load_submission(args)
    if args.list_workspaces and (args.operation or args.request_file):
        parser.error("--list-workspaces cannot be combined with --operation")
    if not args.list_workspaces and saved is None and not (args.operation and args.host_id):
        parser.error("supply --operation and --host-id, or use --list-workspaces")
    if saved is None and args.operation in ("create", "update", "delete") and not (args.input and args.file_name):
        parser.error("configuration operations require --input and --file-name")
    if saved is None and args.operation in ("create", "update") and not args.content:
        parser.error("create/update requires --content")
    if args.operation in ("delete", "reload", "restart") and args.content:
        parser.error("this operation does not accept --content")
    if args.operation in ("reload", "restart") and (args.input or args.file_name or args.apply not in (None, "save")):
        parser.error("standalone reload/restart must not contain configuration or --apply")
    if args.idempotency_key and not args.request_file:
        parser.error("--idempotency-key requires --request-file so retries preserve the original revisions and content")
    opener = build_opener(NoRedirect())
    base = args.url.rstrip("/") + "/openapi/v1"
    request_key = saved["idempotency_key"] if saved else args.idempotency_key or uuid.uuid4().hex
    if saved:
        workspace = saved["workspace"]

    def call(method, path, data=None):
        headers = {"Authorization": "Bearer " + key, "Content-Type": "application/json", "Idempotency-Key": request_key}
        if workspace:
            headers["X-Workspace-Uuid"] = workspace
        req = Request(base + path, data=json.dumps(data).encode() if data is not None else None,
                      headers=headers, method=method)
        try:
            with opener.open(req, timeout=90) as response:
                result = json.load(response)
        except HTTPError as error:
            raise RuntimeError(f"DCA returned HTTP {error.code}; check permissions, configuration revisions and task status") from None
        if not result.get("success"):
            raise RuntimeError("DCA request failed")
        return result["content"]

    if args.list_workspaces:
        print(json.dumps(call("GET", "/workspaces"), ensure_ascii=False))
        return 0
    if saved:
        payload = saved["request"]
        request_file = args.request_file.resolve()
    else:
        if not workspace:
            candidates = call("GET", "/workspaces")
            if len(candidates) != 1:
                raise RuntimeError("use --list-workspaces and select --workspace when zero or multiple workspaces are connected")
            workspace = candidates[0]["workspace_uuid"]

        def target(host):
            item = {"host_id": host}
            if args.operation in ("update", "delete"):
                query = urlencode({"input": args.input, "file_name": args.file_name})
                current = call("GET", "/hosts/" + quote(host, safe="") + "/collector-config?" + query)
                item["revision"] = current["revision"]
            return item

        with ThreadPoolExecutor(max_workers=5) as pool:
            targets = list(pool.map(target, args.host_id))
        payload = {"operation": args.operation, "targets": targets, "apply": args.apply or "save"}
        if args.operation in ("create", "update", "delete"):
            payload.update(input=args.input, file_name=args.file_name)
        if args.content:
            payload["content"] = args.content.read_text(encoding="utf-8")
        request_file = save_submission(args.request_file, {"version": 1, "url": args.url.rstrip("/"),
            "workspace": workspace, "idempotency_key": request_key, "request": payload})
    print(json.dumps({"idempotency_key": request_key, "request_file": str(request_file)}), flush=True)
    task = call("POST", "/tasks", payload)
    print(json.dumps(task, ensure_ascii=False), flush=True)
    if args.wait:
        path = "/tasks/" + quote(task["id"], safe="")
        while True:
            progress = call("GET", path)
            print(json.dumps(progress, ensure_ascii=False), flush=True)
            if progress["task"]["state"] == "paused":
                raise RuntimeError("task is paused; review it before resuming")
            if progress["task"]["state"] == "completed":
                bad = sum(row["count"] for row in progress["counts"] if row["state"] != "succeeded")
                return 1 if bad else 0
            time.sleep(2)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, RuntimeError, KeyError, TypeError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
