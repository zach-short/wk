"""Tests of scripts/release.sh, run with fake gh, go and codesign and local Git repositories.

usage: python3 scripts/test_release_retry.py
"""
import hashlib
import json
import os
import signal
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

RELEASE_SCRIPT = Path(__file__).resolve().with_name("release.sh")
VERSION = "1.2.3"
TAG = f"v{VERSION}"
ARM_ARCHIVE = f"wk_{VERSION}_darwin_arm64.tar.gz"
AMD_ARCHIVE = f"wk_{VERSION}_darwin_amd64.tar.gz"
PUBLISHED_FILES = (ARM_ARCHIVE, AMD_ARCHIVE, "checksums.txt")
IDENTITY = "Developer ID Application: Zach Short (X9V4L6HR2R)"
OLD_FORMULA = 'class Wk < Formula\n  version "1.2.2"\nend\n'
LOOKUP = [
    "gh", "release", "view", TAG, "--repo", "zach-short/wk",
    "--json", "isDraft,assets", "--jq", ".isDraft, .assets[].name",
]

FAKE_COMMAND = r'''
import json
import os
import shutil
import signal
import subprocess
import sys
import uuid
from pathlib import Path

NAME = Path(sys.argv[0]).name
ARGUMENTS = sys.argv[1:]
WORLD = Path(os.environ["FAKE_WORLD"])
GO_VARIABLES = ("CGO_ENABLED", "GOOS", "GOARCH", "GOTOOLCHAIN")


def record_call():
    call = {
        "command": [NAME, *ARGUMENTS],
        "environment": {key: os.environ.get(key) for key in GO_VARIABLES},
        "temporary": os.listdir(os.environ["TMPDIR"]),
    }
    with open(WORLD / "calls", "a", encoding="utf-8") as calls:
        calls.write(json.dumps(call) + "\n")


def fail(message):
    print(message, file=sys.stderr)
    sys.exit(1)


def option_values(option):
    return [ARGUMENTS[i + 1] for i, value in enumerate(ARGUMENTS) if value == option]


def signal_release_script(number):
    parent = os.getppid()
    process = subprocess.run(
        ["ps", "-ww", "-o", "lstart=,command=", "-p", str(parent)],
        capture_output=True, text=True, check=True,
    )
    if os.environ["FAKE_RELEASE_SCRIPT"] not in process.stdout:
        fail(f"process {parent} is not the release script: {process.stdout}")
    os.kill(parent, number)


def go_build():
    Path(option_values("-o")[0]).write_text(f"build {uuid.uuid4()}\n", encoding="utf-8")


def codesign():
    if "--force" in ARGUMENTS:
        with open(ARGUMENTS[-1], "a", encoding="utf-8") as binary:
            binary.write(f"signature {uuid.uuid4()}\n")


def release_view(release):
    if option_values("--json") != ["isDraft,assets"]:
        fail("unexpected --json")
    if option_values("--jq") != [".isDraft, .assets[].name"]:
        fail("unexpected --jq")
    if not release.is_dir():
        fail("release not found")
    print("true" if (WORLD / "draft").exists() else "false")
    for asset in sorted(release.iterdir()):
        print(asset.name)


def release_create(release):
    if release.exists():
        fail(f"a release with the same tag name already exists: {release.name}")
    release.mkdir()
    for asset in ARGUMENTS[ARGUMENTS.index("--generate-notes") + 1:]:
        shutil.copy(asset, release)


def release_download(release):
    for pattern in option_values("--pattern"):
        for asset in release.glob(pattern):
            shutil.copy(asset, option_values("--dir")[0])


def gh():
    subcommand = " ".join(ARGUMENTS[:2])
    if subcommand == os.environ.get("FAKE_GH_FAILS_AT"):
        fail(os.environ["FAKE_GH_ERROR"])
    if subcommand == os.environ.get("FAKE_GH_SIGNALS_AT"):
        signal_release_script(signal.Signals[os.environ["FAKE_GH_SIGNAL"]])
        return
    if subcommand == "repo clone":
        sys.exit(subprocess.call(["git", "clone", "--quiet", str(WORLD / "tap.git"), ARGUMENTS[3]]))
    release = WORLD / "releases" / ARGUMENTS[2]
    {
        "release view": release_view,
        "release create": release_create,
        "release download": release_download,
    }[subcommand](release)


record_call()
if NAME == os.environ.get("FAKE_FAILING_COMMAND"):
    fail(f"{NAME} failed")
{"go": go_build, "codesign": codesign, "gh": gh}[NAME]()
'''


def sha256(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def expected_formula(arm_hash, amd_hash):
    base = f"https://github.com/zach-short/wk/releases/download/{TAG}"
    return f'''class Wk < Formula
  desc "Warm git worktrees for parallel agents, and cleanup of finished ones"
  homepage "https://github.com/zach-short/wk"
  version "{VERSION}"

  depends_on :macos

  on_arm do
    url "{base}/{ARM_ARCHIVE}"
    sha256 "{arm_hash}"
  end
  on_intel do
    url "{base}/{AMD_ARCHIVE}"
    sha256 "{amd_hash}"
  end

  def install
    bin.install "wk"
  end

  test do
    assert_match "wk #{{version}}", shell_output("#{{bin}}/wk version")
  end
end
'''


class ReleaseTestCase(unittest.TestCase):
    def setUp(self):
        self.enter_world()

    def enter_world(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.world = Path(folder.name).resolve()
        self.temporary = self.world / "temporary"
        self.release = self.world / "releases" / TAG
        for name in ("bin", "home", "releases", "temporary"):
            (self.world / name).mkdir()
        self.environment = self.isolated_environment()
        self.write_fake_commands()
        self.create_source_repository()
        self.create_tap_repository()

    def isolated_environment(self):
        config = self.world / "gitconfig"
        config.write_text(
            "[user]\n\tname = Release Test\n\temail = release-test@example.invalid\n"
            "[init]\n\tdefaultBranch = main\n",
            encoding="utf-8",
        )
        return {
            "PATH": f"{self.world / 'bin'}{os.pathsep}{os.environ['PATH']}",
            "HOME": str(self.world / "home"),
            "TMPDIR": str(self.temporary),
            "LC_ALL": "C",
            "GIT_CONFIG_GLOBAL": str(config),
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_TERMINAL_PROMPT": "0",
            "FAKE_WORLD": str(self.world),
            "FAKE_RELEASE_SCRIPT": str(RELEASE_SCRIPT),
        }

    def write_fake_commands(self):
        for name in ("gh", "go", "codesign"):
            command = self.world / "bin" / name
            command.write_text(f"#!{sys.executable}\n{FAKE_COMMAND}", encoding="utf-8")
            command.chmod(0o755)

    def git(self, folder, *arguments):
        result = subprocess.run(
            ["git", "-C", str(folder), *arguments],
            env=self.environment, capture_output=True, text=True, check=True,
        )
        return result.stdout

    def create_repository(self, name, file, text):
        checkout = self.world / name
        (checkout / file).parent.mkdir(parents=True)
        (checkout / file).write_text(text, encoding="utf-8")
        self.git(self.world, "init", "--quiet", "--bare", f"{name}.git")
        self.git(checkout, "init", "--quiet")
        self.git(checkout, "add", file)
        self.git(checkout, "commit", "--quiet", "-m", "start")
        self.git(checkout, "remote", "add", "origin", str(self.world / f"{name}.git"))
        self.git(checkout, "push", "--quiet", "origin", "main")
        return checkout

    def create_source_repository(self):
        self.source = self.create_repository("wk", "cmd/wk/main.go", "package main\n")
        self.git(self.source, "tag", "-a", TAG, "-m", f"wk {TAG}")
        self.git(self.source, "push", "--quiet", "origin", TAG)

    def create_tap_repository(self):
        self.create_repository("tap", "Formula/wk.rb", OLD_FORMULA)
        self.tap = self.world / "tap.git"

    def run_release(self, *arguments, **faults):
        (self.world / "calls").write_text("", encoding="utf-8")
        return subprocess.run(
            [str(RELEASE_SCRIPT), *(arguments or (VERSION,))],
            cwd=self.source, env={**self.environment, **faults},
            capture_output=True, text=True, timeout=60,
        )

    def run_with_failed_clone(self):
        return self.run_release(
            FAKE_GH_FAILS_AT="repo clone", FAKE_GH_ERROR="error connecting to api.github.com"
        )

    def refuse_pushes(self):
        hook = self.tap / "hooks" / "pre-receive"
        hook.parent.mkdir(exist_ok=True)
        hook.write_text("#!/bin/sh\nexit 1\n", encoding="utf-8")
        hook.chmod(0o755)
        return hook

    def publish_release(self):
        self.release.mkdir()
        for name in (ARM_ARCHIVE, AMD_ARCHIVE):
            (self.release / name).write_bytes(f"published {name}\n".encode())
        self.write_checksums(ARM_ARCHIVE, AMD_ARCHIVE)

    def write_checksums(self, *names):
        lines = [f"{sha256(self.release / name)}  {name}\n" for name in names]
        (self.release / "checksums.txt").write_text("".join(lines), encoding="utf-8")

    def recorded_calls(self):
        lines = (self.world / "calls").read_text(encoding="utf-8").splitlines()
        return [json.loads(line) for line in lines]

    def commands(self):
        return [call["command"] for call in self.recorded_calls()]

    def subcommands(self):
        return [" ".join(c[:3]) if c[0] == "gh" else c[0] for c in self.commands()]

    def published_state(self):
        return {path.name: path.read_bytes() for path in self.release.iterdir()}

    def tap_head(self):
        return self.git(self.tap, "rev-parse", "main").strip()

    def tap_formula(self):
        return self.git(self.tap, "show", "main:Formula/wk.rb")

    def published_formula(self):
        return expected_formula(
            sha256(self.release / ARM_ARCHIVE), sha256(self.release / AMD_ARCHIVE)
        )

    def assert_succeeded(self, result):
        self.assertEqual(result.returncode, 0, result.stderr)

    def assert_stopped_without_change(self, state, head, result, text):
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(len(result.stderr.splitlines()), 1, result.stderr)
        self.assertIn(text, result.stderr)
        self.assertNotIn("go", self.subcommands())
        self.assertNotIn("gh release create", self.subcommands())
        self.assertEqual(self.published_state(), state)
        self.assertEqual(self.tap_head(), head)


class FirstRunTest(ReleaseTestCase):
    def expected_commands(self, temporary):
        commands = []
        for architecture in ("arm64", "amd64"):
            binary = f"{temporary}/{architecture}/wk"
            commands += [
                ["go", "build", "-trimpath", "-ldflags", f"-s -w -X main.version={VERSION}",
                 "-o", binary, "./cmd/wk"],
                ["codesign", "--force", "--timestamp", "--identifier",
                 "com.github.zach-short.wk", "-s", IDENTITY, binary],
                ["codesign", "--verify", "--strict", binary],
            ]
        return commands + [
            ["gh", "release", "create", TAG, "--repo", "zach-short/wk", "--verify-tag",
             "--title", f"wk {TAG}", "--generate-notes", f"{temporary}/out/{AMD_ARCHIVE}",
             f"{temporary}/out/{ARM_ARCHIVE}", f"{temporary}/out/checksums.txt"],
            ["gh", "repo", "clone", "zach-short/homebrew-tap", f"{temporary}/tap"],
        ]

    def test_first_run_makes_the_known_calls(self):
        self.assert_succeeded(self.run_release())
        commands = [command for command in self.commands() if command != LOOKUP]
        temporary = os.path.dirname(commands[-1][-1])
        self.assertEqual(commands, self.expected_commands(temporary))

    def test_first_run_builds_both_architectures_for_darwin(self):
        self.assert_succeeded(self.run_release())
        builds = [c["environment"] for c in self.recorded_calls() if c["command"][0] == "go"]
        self.assertEqual(builds, [
            {"CGO_ENABLED": "0", "GOOS": "darwin", "GOARCH": architecture, "GOTOOLCHAIN": "local"}
            for architecture in ("arm64", "amd64")
        ])

    def test_first_run_publishes_the_files_and_the_formula(self):
        self.assert_succeeded(self.run_release())
        self.assertEqual(set(self.published_state()), set(PUBLISHED_FILES))
        self.assertEqual(self.tap_formula(), self.published_formula())
        self.assertEqual(self.git(self.tap, "log", "-1", "--format=%s", "main"), f"wk {VERSION}\n")

    def test_first_run_looks_for_the_release_once_before_the_build(self):
        self.assert_succeeded(self.run_release())
        self.assertEqual(self.commands()[0], LOOKUP)
        self.assertEqual(self.commands().count(LOOKUP), 1)

    def test_failed_build_or_signature_publishes_nothing(self):
        for name in ("go", "codesign"):
            with self.subTest(name):
                self.enter_world()
                result = self.run_release(FAKE_FAILING_COMMAND=name)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(self.subcommands()[-1], name)
                self.assertFalse(self.release.exists())
                self.assertEqual(self.tap_formula(), OLD_FORMULA)

    def test_tag_that_is_not_on_origin_stops_before_any_command(self):
        result = self.run_release("9.9.9")
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr, "release: v9.9.9 is not on origin; tag and push it first\n"
        )
        self.assertEqual(self.commands(), [])

    def test_missing_version_prints_the_usage_line(self):
        result = self.run_release("")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("usage: scripts/release.sh <version without v>", result.stderr)


class SecondRunTest(ReleaseTestCase):
    def assert_second_run_completes(self, state):
        self.assert_succeeded(self.run_release())
        self.assertEqual(
            self.subcommands(), ["gh release view", "gh release download", "gh repo clone"]
        )
        self.assertEqual(self.published_state(), state)
        self.assertEqual(self.tap_formula(), self.published_formula())

    def test_second_run_completes_after_a_failed_clone(self):
        self.assertNotEqual(self.run_with_failed_clone().returncode, 0)
        state = self.published_state()
        self.assertEqual(self.tap_formula(), OLD_FORMULA)
        self.assert_second_run_completes(state)

    def test_second_run_completes_after_a_refused_push(self):
        hook = self.refuse_pushes()
        self.assertEqual(self.run_release().returncode, 1)
        state = self.published_state()
        self.assertEqual(self.tap_formula(), OLD_FORMULA)
        hook.unlink()
        self.assert_second_run_completes(state)

    def test_second_run_exits_1_when_its_push_is_refused(self):
        self.publish_release()
        self.refuse_pushes()
        self.assertEqual(self.run_release().returncode, 1)
        self.assertIn("gh repo clone", self.subcommands())
        self.assertEqual(self.tap_formula(), OLD_FORMULA)

    def test_equal_formula_makes_no_commit(self):
        self.assert_succeeded(self.run_release())
        head, state = self.tap_head(), self.published_state()
        result = self.run_release()
        self.assert_succeeded(result)
        self.assertIn(f"already has wk {VERSION}", result.stdout)
        self.assertEqual(self.tap_head(), head)
        self.assertEqual(self.published_state(), state)
        self.assertNotIn("go", self.subcommands())


class DamagedReleaseTest(ReleaseTestCase):
    def assert_run_stops(self, text):
        state, head = self.published_state(), self.tap_head()
        self.assert_stopped_without_change(state, head, self.run_release(), text)
        self.assertNotIn("gh repo clone", self.subcommands())

    def test_missing_file_stops(self):
        for name in PUBLISHED_FILES:
            with self.subTest(name):
                self.enter_world()
                self.publish_release()
                (self.release / name).unlink()
                self.assert_run_stops(name)

    def test_wrong_hash_stops(self):
        for name in (ARM_ARCHIVE, AMD_ARCHIVE):
            with self.subTest(name):
                self.enter_world()
                self.publish_release()
                (self.release / name).write_bytes(b"other bytes\n")
                self.assert_run_stops(name)

    def test_archive_without_a_checksum_stops(self):
        for listed, unlisted in ((ARM_ARCHIVE, AMD_ARCHIVE), (AMD_ARCHIVE, ARM_ARCHIVE)):
            with self.subTest(unlisted):
                self.enter_world()
                self.publish_release()
                self.write_checksums(listed)
                self.assert_run_stops(unlisted)

    def test_draft_release_stops(self):
        self.publish_release()
        (self.world / "draft").touch()
        self.assert_run_stops("draft")


class UnknownErrorTest(ReleaseTestCase):
    def test_unknown_lookup_error_stops(self):
        errors = (
            "error connecting to api.github.com",
            "HTTP 502: Bad Gateway (https://api.github.com/repos/zach-short/wk/releases)",
            "GraphQL: Could not resolve to a Repository with the name 'zach-short/wk'.",
            "proxy: release not found",
            "",
        )
        for error in errors:
            with self.subTest(error):
                self.enter_world()
                result = self.run_release(FAKE_GH_FAILS_AT="release view", FAKE_GH_ERROR=error)
                self.assertEqual(result.returncode, 1)
                self.assertIn(error, result.stderr)
                self.assertEqual(self.subcommands(), ["gh release view"])
                self.assertFalse(self.release.exists())
                self.assertEqual(self.tap_formula(), OLD_FORMULA)

    def test_failed_download_stops(self):
        self.publish_release()
        state, head = self.published_state(), self.tap_head()
        result = self.run_release(
            FAKE_GH_FAILS_AT="release download", FAKE_GH_ERROR="error connecting to github.com"
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.subcommands(), ["gh release view", "gh release download"])
        self.assertEqual(self.published_state(), state)
        self.assertEqual(self.tap_head(), head)


class TemporaryFolderTest(ReleaseTestCase):
    def assert_temporary_folder_removed(self):
        seen = [call["temporary"] for call in self.recorded_calls()]
        if not any(seen):
            self.skipTest("mktemp -d does not use TMPDIR on this system")
        self.assertEqual(os.listdir(self.temporary), [])

    def restore_default_signal(self, number):
        previous = signal.signal(number, signal.default_int_handler)
        self.addCleanup(signal.signal, number, previous)

    def test_folder_goes_away_after_success(self):
        self.assert_succeeded(self.run_release())
        self.assert_temporary_folder_removed()
        self.assert_succeeded(self.run_release())
        self.assert_temporary_folder_removed()

    def test_folder_goes_away_after_a_failed_command(self):
        for subcommand in ("release view", "release create", "repo clone"):
            with self.subTest(subcommand):
                self.enter_world()
                result = self.run_release(FAKE_GH_FAILS_AT=subcommand, FAKE_GH_ERROR="network down")
                self.assertNotEqual(result.returncode, 0)
                self.assert_temporary_folder_removed()

    def test_folder_goes_away_after_a_refused_push(self):
        self.refuse_pushes()
        self.assertEqual(self.run_release().returncode, 1)
        self.assert_temporary_folder_removed()

    def test_folder_goes_away_after_a_wrong_hash(self):
        self.publish_release()
        (self.release / ARM_ARCHIVE).write_bytes(b"other bytes\n")
        self.assertEqual(self.run_release().returncode, 1)
        self.assert_temporary_folder_removed()

    def test_folder_goes_away_after_a_signal(self):
        for name in ("SIGHUP", "SIGINT", "SIGTERM"):
            with self.subTest(name):
                self.enter_world()
                self.restore_default_signal(signal.Signals[name])
                result = self.run_release(FAKE_GH_SIGNALS_AT="repo clone", FAKE_GH_SIGNAL=name)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(self.subcommands()[-1], "gh repo clone")
                self.assertEqual(self.tap_formula(), OLD_FORMULA)
                self.assert_temporary_folder_removed()


if __name__ == "__main__":
    unittest.main()
