"""Offline client regressions: accepted mutations with lost responses."""

from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from urllib.error import HTTPError

import manage


class LostResponseDCA:
    def __init__(self, operation):
        self.operation = operation
        self.accepted = None
        self.reads = 0
        self.posts = []

    def open(self, request, timeout):
        if request.get_method() == "GET":
            self.reads += 1
            if self.accepted:
                if self.operation == "delete":
                    raise HTTPError(request.full_url, 404, "deleted", {}, None)
                revision = "b" * 64
            else:
                revision = "a" * 64
            content = {"revision": revision}
        else:
            body = json.loads(request.data)
            key = request.get_header("Idempotency-key")
            self.posts.append((key, body))
            if self.accepted is None:
                self.accepted = (key, body)
                raise OSError("response lost after the task was accepted")
            if self.accepted != (key, body):
                raise HTTPError(request.full_url, 409, "different request", {}, None)
            content = {"id": "original-task", "state": "active"}
        return io.BytesIO(json.dumps({"success": True, "content": content}).encode())


class ManageReplayTests(unittest.TestCase):
    def invoke(self, args, server):
        output = io.StringIO()
        with patch.dict(os.environ, {"DCA_OPENAPI_TOKEN": "test-deployment-credential", "DCA_WORKSPACE_UUID": ""}), \
             patch("sys.argv", ["manage.py", "--url", "https://dca.example"] + args), \
             patch.object(manage, "build_opener", return_value=server), redirect_stdout(output):
            code = manage.main()
        return code, output.getvalue()

    def test_lost_response_replays_original_request_without_rereading_revisions(self):
        for operation in ["create", "update", "delete", "reload", "restart"]:
            with self.subTest(operation=operation), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                request_file = root / "request.json"
                content_file = root / "cpu.conf"
                content_file.write_text('[[inputs.cpu]]\npercpu=false\n')
                server = LostResponseDCA(operation)
                args = ["--operation", operation, "--host-id", "host-1", "--workspace", "workspace-a",
                        "--request-file", str(request_file), "--idempotency-key", "original-key"]
                if operation in ["create", "update", "delete"]:
                    args += ["--input", "cpu", "--file-name", "cpu.conf"]
                if operation in ["create", "update"]:
                    args += ["--content", str(content_file)]
                with self.assertRaisesRegex(OSError, "response lost"):
                    self.invoke(args, server)
                saved = json.loads(request_file.read_text())
                self.assertNotIn("test-deployment-credential", request_file.read_text())
                self.assertEqual(request_file.stat().st_mode & 0o777, 0o600)
                self.assertEqual(saved["workspace"], "workspace-a")
                if operation in ["update", "delete"]:
                    self.assertEqual(saved["request"]["targets"][0]["revision"], "a" * 64)
                reads_before_retry = server.reads
                content_file.unlink()
                code, output = self.invoke(["--request-file", str(request_file)], server)
                self.assertEqual(code, 0)
                self.assertIn("original-task", output)
                self.assertEqual(server.posts[0], server.posts[1])
                self.assertEqual(server.reads, reads_before_retry)

    def test_replay_rejects_different_origin_workspace_key_and_content(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "request.json"
            saved = {"version": 1, "url": "https://dca.example", "workspace": "workspace-a",
                     "idempotency_key": "key-a", "request": {"operation": "update", "input": "cpu",
                     "file_name": "cpu.conf", "content": "[[inputs.cpu]]", "apply": "save",
                     "targets": [{"host_id": "host-1", "revision": "a" * 64}]}}
            manage.save_submission(path, saved)
            content_file = Path(directory) / "changed.conf"
            content_file.write_text("changed")
            for args in [["--url", "https://other.example"], ["--workspace", "workspace-b"],
                         ["--idempotency-key", "key-b"], ["--host-id", "host-2"],
                         ["--operation", "delete"], ["--content", str(content_file)]]:
                with self.subTest(args=args):
                    server = LostResponseDCA("update")
                    with self.assertRaises(RuntimeError):
                        self.invoke(["--request-file", str(path)] + args, server)
                    self.assertEqual(server.reads, 0)
                    self.assertEqual(server.posts, [])

    def test_existing_request_file_is_never_overwritten(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "request.json"
            path.write_text("original")
            with self.assertRaises(FileExistsError):
                manage.save_submission(path, {"request": "new"})
            self.assertEqual(path.read_text(), "original")


if __name__ == "__main__":
    unittest.main()
