#!/usr/bin/env python3
"""Exercise the CI Go installation block with local download fixtures."""
import concurrent.futures
import os
from pathlib import Path
import platform
import subprocess
import tarfile
import tempfile
import textwrap
import unittest

CI_CONFIG = Path(__file__).resolve().parents[1] / "gitlab-ci.yml"
CI_TEXT = CI_CONFIG.read_text()
BLOCK_START = CI_TEXT.index('  - |\n    export GO_DIST_ARCH=') + len('  - |\n')
BLOCK_END = CI_TEXT.index('\n  - go version', BLOCK_START)
INSTALL_SCRIPT = textwrap.dedent(CI_TEXT[BLOCK_START:BLOCK_END])
ARCH = {"x86_64": "amd64", "aarch64": "arm64"}[platform.machine()]


class ToolchainInstallTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="ci-go-test-")
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        curl = self.bin / "curl"
        curl.write_text("""#!/usr/bin/env python3
import fcntl, os, pathlib, shutil, sys, time
root = pathlib.Path(os.environ['CI_TOOLCHAIN_TEST_ROOT'])
if '--retry-all-errors' in sys.argv:
    sys.exit(2)
with (root / 'calls.lock').open('w') as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    counter = root / 'calls'
    count = int(counter.read_text()) + 1 if counter.exists() else 1
    counter.write_text(str(count))
mode = os.environ.get('CI_TOOLCHAIN_TEST_MODE', 'valid')
time.sleep(0.05)
if mode == 'fail':
    sys.exit(22)
output = pathlib.Path(sys.argv[sys.argv.index('-o') + 1])
archive = root / 'archive.tar.gz'
if mode == 'truncated_first' and count == 1:
    output.write_bytes(archive.read_bytes()[:30])
else:
    shutil.copyfile(archive, output)
""")
        curl.chmod(0o755)
        self.archive(f"go version go1.26.2 linux/{ARCH}")
        self.env = dict(os.environ, DK_GO_VERSION="1.26.2",
                        CI_PROJECT_DIR=str(self.root / "job"),
                        CI_TOOLCHAIN_TEST_ROOT=str(self.root),
                        PATH=str(self.bin) + os.pathsep + os.environ["PATH"])

    def archive(self, version):
        program = self.root / "go"
        program.write_text("#!/bin/sh\necho '" + version + "'\n")
        program.chmod(0o755)
        with tarfile.open(self.root / "archive.tar.gz", "w:gz") as archive:
            archive.add(program, arcname="go/bin/go")

    def run_install(self, mode="valid", job="job"):
        env = dict(self.env, CI_TOOLCHAIN_TEST_MODE=mode)
        env["CI_PROJECT_DIR"] = str(self.root / job)
        return subprocess.run(["bash", "-euo", "pipefail", "-c",
                               INSTALL_SCRIPT + "\ngo version"], env=env,
                              capture_output=True, text=True, timeout=15)

    def installed(self, job="job"):
        return self.root / f"{job}.go-toolchain" / "1.26.2" / "bin/go"

    def assert_clean(self):
        self.assertEqual(list(self.root.glob("*.go-toolchain/.install.??????")), [])

    def test_concurrent_jobs_use_separate_installs(self):
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            results = list(pool.map(lambda job: self.run_install(job=job),
                                    ["first", "second"]))
        for result in results:
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn(f"go version go1.26.2 linux/{ARCH}", result.stdout)
        self.assertEqual((self.root / "calls").read_text(), "2")
        self.assertTrue(self.installed("first").exists())
        self.assertTrue(self.installed("second").exists())
        self.assertNotEqual(self.installed("first").stat().st_ino,
                            self.installed("second").stat().st_ino)
        self.assert_clean()

    def test_truncated_archive_is_retried_before_publication(self):
        result = self.run_install("truncated_first")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.root / "calls").read_text(), "2")
        self.assertTrue(self.installed().exists())
        self.assert_clean()

    def test_failed_download_does_not_publish(self):
        result = self.run_install("fail")
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(self.installed().exists())
        self.assertEqual((self.root / "calls").read_text(), "3")
        self.assert_clean()

    def test_wrong_version_is_rejected(self):
        self.archive(f"go version go1.25.0 linux/{ARCH}")
        result = self.run_install()
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(self.installed().exists())
        self.assert_clean()

    def test_failed_download_preserves_previous_install(self):
        result = self.run_install()
        self.assertEqual(result.returncode, 0, result.stderr)
        inode = self.installed().stat().st_ino
        result = self.run_install("fail")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.installed().stat().st_ino, inode)
        self.assert_clean()

    def test_workspace_with_spaces(self):
        result = self.run_install(job="job with spaces")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.installed("job with spaces").exists())
        self.assert_clean()

    def test_invalid_cached_install_is_replaced_after_verification(self):
        self.installed().parent.mkdir(parents=True)
        self.installed().write_text("#!/bin/sh\necho 'go version go0.0.0 linux/invalid'\n")
        self.installed().chmod(0o755)
        result = self.run_install()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f"go version go1.26.2 linux/{ARCH}", result.stdout)
        self.assert_clean()


if __name__ == "__main__":
    unittest.main(verbosity=2)
