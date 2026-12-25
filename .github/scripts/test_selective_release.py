import hashlib
import os
from pathlib import Path
import tempfile
import subprocess
import unittest
from selective_release import ACTIVE_GROUPS, affected, merge, names, platform_baseline, selected_release_groups, build_notes
from unittest.mock import patch


class SelectiveReleaseTests(unittest.TestCase):
    def test_paths(self):
        for group in ("windows", "macos", "server", "fnos"):
            self.assertFalse(affected("android/app/build.gradle.kts", group))
        self.assertTrue(affected("android/app/build.gradle.kts", "android"))
        self.assertTrue(affected("web/src/api.ts", "server"))
        self.assertTrue(affected("internal/updater/source.go", "server"))
        self.assertFalse(affected("desktop/package.json", "windows"))
        self.assertFalse(affected("desktop/package.json", "macos"))
        for group in ACTIVE_GROUPS:
            self.assertFalse(affected("desktop/package.json", group))
            self.assertTrue(affected("VERSION", group))
            self.assertFalse(affected("README.md", group))
            self.assertFalse(affected("docs/guide.md", group))

    def test_disabled_desktop_builds_never_publish(self):
        self.assertEqual(set(ACTIVE_GROUPS), {"android", "server", "fnos"})
        with patch.dict(os.environ, {g.upper(): "success" for g in ("android", "windows", "macos", "server", "fnos")}, clear=True):
            self.assertEqual(set(selected_release_groups()), set(ACTIVE_GROUPS))

    def test_same_version_notes_are_platform_specific(self):
        old = Path.cwd()
        with tempfile.TemporaryDirectory() as tmp:
            try:
                os.chdir(tmp)
                def git(*args):
                    return subprocess.check_output(["git", *args], text=True).strip()
                git("init", "-q")
                git("config", "user.name", "Test")
                git("config", "user.email", "test@example.invalid")
                Path("CHANGELOG.md").write_text("## v2.0.3\n- original\n")
                git("add", ".")
                git("commit", "-qm", "Initial version")
                git("tag", "v2.0.3")
                Path("web").mkdir()
                Path("web/home.ts").write_text("home")
                git("add", ".")
                git("commit", "-qm", "feat(home): discovery filters")
                Path("android").mkdir()
                Path("android/player.kt").write_text("player")
                git("add", ".")
                git("commit", "-qm", "fix(player): resume")
                head = git("rev-parse", "HEAD")
                server = build_notes("2.0.3", 12, head, "server")
                android = build_notes("2.0.3", 12, head, "android")
                self.assertIn("Build 12", server)
                self.assertIn("discovery filters", server)
                self.assertNotIn("fix(player)", server)
                self.assertIn("fix(player)", android)
                self.assertNotIn("discovery filters", android)
                self.assertIn("original", server)
            finally:
                os.chdir(old)

    def test_partial_build_preserves_server_and_desktop(self):
        old = Path.cwd()
        with tempfile.TemporaryDirectory() as tmp:
            try:
                os.chdir(tmp)
                Path("CHANGELOG.md").write_text("## v2.0.3\n- test\n")
                root = Path("release-assets")
                root.mkdir()
                v = "2.0.3"
                for group in ("android", "windows", "macos", "server", "fnos"):
                    for name in names(v)[group].values():
                        (root / name).write_bytes(name.encode())
                (root / "SHA256SUMS").write_text("".join(
                    f"{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n"
                    for name in names(v)["server"].values()))
                (root / "FPK-SHA256SUMS").write_text("".join(
                    f"{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n"
                    for name in names(v)["fnos"].values()))
                first, _ = merge(v, {}, {}, ["android", "windows", "macos", "server", "fnos"],
                                 root, 10, "a" * 40, "Yccci/mooncast")
                # A new release needs only active platform assets.
                for group in ("windows", "macos"):
                    for name in names(v)[group].values():
                        (root / name).unlink()
                active_only, _ = merge(v, {}, {}, list(ACTIVE_GROUPS), root, 11, "b" * 40, "Yccci/mooncast")
                self.assertNotIn("windows", active_only["assets"])
                self.assertNotIn("macos_arm64", active_only["assets"])
                (root / names(v)["android"]["tv"]).write_bytes(b"new TV APK")
                second, _ = merge(v, {}, first, ["android"], root, 11, "b" * 40, "Yccci/mooncast")
                self.assertEqual(second["build_number"], 10)
                self.assertEqual(second["commit"], "a" * 40)
                self.assertEqual(second["windows"], first["windows"])
                self.assertEqual(second["macos_arm64"], first["macos_arm64"])
                self.assertEqual(second["assets"]["linux-amd64"], first["assets"]["linux-amd64"])
                self.assertEqual(second["tv"]["version_code"], 1000011)
                self.assertIn("Build 11", second["tv"]["changelog"])
                self.assertEqual(second["notes"], first["notes"])
                self.assertEqual(second["platform_builds"]["android"]["commit"], "b" * 40)
                third, _ = merge(v, {}, second, ["server"], root, 12, "c" * 40, "Yccci/mooncast")
                self.assertEqual(third["tv"], second["tv"])
                self.assertEqual(third["build_number"], 12)
                self.assertIn("Build 12", third["notes"])
                self.assertEqual(third["platform_builds"]["windows"]["build_number"], 10)
                # A failed FPK job must not change old FPK metadata or checksum.
                self.assertEqual(third["platform_builds"]["fnos"], first["platform_builds"]["fnos"])
                self.assertEqual(third["assets"]["fnos-arm"], first["assets"]["fnos-arm"])
                self.assertEqual(platform_baseline(third, v, "fnos"), "a" * 40)
                # Verify migration of an old combined server / fnOS manifest.
                old_combined = {**first, "platform_builds": dict(first["platform_builds"])}
                del old_combined["platform_builds"]["fnos"]
                self.assertEqual(platform_baseline(old_combined, v, "fnos"), "a" * 40)
                migrated, _ = merge(v, {}, old_combined, ["server"], root, 13, "d" * 40, "Yccci/mooncast")
                self.assertEqual(migrated["platform_builds"]["fnos"]["commit"], "a" * 40)
                # Successful FPKs advance their own build metadata.
                fourth, _ = merge(v, {}, third, ["server", "fnos"], root, 14, "e" * 40, "Yccci/mooncast")
                self.assertEqual(fourth["platform_builds"]["fnos"]["build_number"], 14)
                self.assertEqual(fourth["build_number"], 14)
            finally:
                os.chdir(old)


if __name__ == "__main__":
    unittest.main()
