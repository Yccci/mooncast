"""Select changed MoonCast platforms and merge only successfully built release assets."""
import base64
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

GROUPS = ("android", "windows", "macos", "server", "fnos")
# Keep historical desktop asset metadata, but never schedule or publish desktop builds.
ACTIVE_GROUPS = ("android", "server", "fnos")
CLIENTS = {"mobile", "tv", "tv_legacy", "windows", "macos_arm64"}
SHARED = {"VERSION", "LICENSE", "NOTICE"}
STATE = Path("release-state.json")
PREVIOUS = Path("previous-version.json")


def run(*args):
    return subprocess.run(args, text=True, capture_output=True, check=True).stdout


def version():
    v = Path("VERSION").read_text().strip()
    if not re.fullmatch(r"\d+\.\d+\.\d+(?:-beta(?:\.\d+)?)?", v):
        raise ValueError("Invalid VERSION: " + v)
    return v


def names(v):
    return {
        "android": {"mobile": f"mooncast-mobile-v{v}.apk",
                    "tv": f"mooncast-tv-v{v}.apk",
                    "tv_legacy": f"mooncast-legacy-tv-v{v}.apk"},
        "windows": {"windows": f"mooncast-windows-x64-v{v}-setup.exe"},
        "macos": {"macos_arm64": f"mooncast-macos-arm64-v{v}.dmg"},
        "server": {"linux-amd64": f"mooncast-v{v}-linux-amd64.tar.gz",
                   "linux-arm64": f"mooncast-v{v}-linux-arm64.tar.gz",
                   "docker-kit": f"mooncast-v{v}-docker-kit.zip"},
        "fnos": {"fnos-x86": f"mooncast_{v}_x86.fpk",
                 "fnos-arm": f"mooncast_{v}_arm.fpk"},
    }


def affected(path, group):
    if group not in ACTIVE_GROUPS:
        return False
    if path in SHARED or path.startswith(("assets/", ".github/scripts/")) or path == ".github/workflows/auto-release.yml":
        return True
    if group == "android":
        return path.startswith("android/") or path == ".github/workflows/release-android.yml"
    return (path.startswith(("web/", "internal/", "cmd/", "deploy/")) or
            path in {"go.mod", "go.sum", "CHANGELOG.md", ".github/workflows/release-server.yml"})


def load_release(v):
    repo = os.environ["GITHUB_REPOSITORY"]
    # A missing release is normal; authentication/network errors are not.
    response = subprocess.run(["gh", "api", "--include", f"repos/{repo}/releases/tags/v{v}"],
                              text=True, capture_output=True)
    if response.returncode:
        if re.search(r"HTTP/[^\s]+\s+404\b", response.stdout):
            STATE.write_text("{}")
            PREVIOUS.write_text("{}")
            return {}, {}
        raise RuntimeError(response.stderr or "Cannot query release")
    body = response.stdout.replace("\r\n", "\n").split("\n\n", 1)[1]
    release = json.loads(body)
    if release.get("tag_name") != "v" + v:
        raise ValueError("Unexpected release tag")
    previous = {}
    if any(a["name"] == "version.json" for a in release["assets"]):
        run("gh", "release", "download", "v" + v, "--pattern", "version.json",
            "--output", str(PREVIOUS), "--clobber")
        previous = json.loads(PREVIOUS.read_text())
        if previous.get("latest_version") != v:
            raise ValueError("Previous manifest version mismatch")
    else:
        PREVIOUS.write_text("{}")
    STATE.write_text(json.dumps(release))
    return release, previous


def changed_since(base, head):
    if not base or not re.fullmatch(r"[0-9a-f]{40}", base) or base == "0" * 40:
        return None
    try:
        return run("git", "diff", "--name-only", "-z", base, head).split("\0")
    except subprocess.CalledProcessError:
        return None


def platform_baseline(previous, v, group):
    builds = previous.get("platform_builds", {})
    state = builds.get(group, {})
    baseline = state.get("commit")
    # Existing manifests grouped FPKs with server packages. Migrate their
    # baseline only when both FPK assets exist.
    if group == "fnos" and not state and all(
        key in previous.get("assets", {}) for key in names(v)["fnos"]
    ):
        baseline = builds.get("server", {}).get("commit")
    if not baseline and not builds and previous.get("build_number", 0) > 0:
        if all(key in previous.get("assets", {}) for key in names(v)[group]):
            baseline = previous.get("commit")
    return baseline


def plan():
    v = version()
    release, previous = load_release(v)
    target = os.getenv("TARGET", "all") or "all"
    manual = os.getenv("EVENT") == "workflow_dispatch"
    head, before = os.environ["GITHUB_SHA"], os.getenv("BEFORE", "")
    selected = {}
    remote_names = {asset["name"] for asset in release.get("assets", [])}
    for group in ACTIVE_GROUPS:
        baseline = platform_baseline(previous, v, group)
        paths = changed_since(baseline or before, head)
        missing = not all(name in remote_names for name in names(v)[group].values())
        selected[group] = (
            not release or
            (target in ("all", group) or (target == "server" and group == "fnos")
             if manual else missing or not baseline or paths is None or any(affected(p, group) for p in paths))
        )
    # FPKs always package the exact Linux binaries from this run.
    if selected["fnos"]:
        selected["server"] = True
    print("Selected:", selected)
    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        print(f"version={v}\nnew_release={str(not bool(release)).lower()}", file=out)
        for group, enabled in selected.items():
            print(f"{group}={str(enabled).lower()}", file=out)


def release_notes(v):
    lines = Path("CHANGELOG.md").read_text(encoding="utf-8").splitlines()
    out = []
    capture = False
    for line in lines:
        if line.strip() == f"## v{v}":
            capture = True
        elif capture and line.startswith("## v"):
            break
        if capture:
            out.append(line)
    return "\n".join(out).strip() or f"月映 · MoonCast v{v}"


def version_changes(v, commit, group):
    """Cumulative changes within this version, limited to the platform being built."""
    try:
        base = run("git", "rev-parse", "--verify", f"refs/tags/v{v}^{{commit}}").strip()
        if base == commit:
            return []
        run("git", "merge-base", "--is-ancestor", base, commit)
        records = run("git", "log", "--first-parent", "--format=%H%x09%s", f"{base}..{commit}").splitlines()
        changes = []
        for record in records:
            sha, sep, subject = record.partition("\t")
            if not sep:
                continue
            paths = run("git", "diff-tree", "--first-parent", "--no-commit-id", "--name-only", "-r", sha).splitlines()
            if not any(affected(path, group) for path in paths):
                continue
            # Commit subjects are data, not Markdown markup or executable commands.
            subject = re.sub(r"[\x00-\x1f\x7f]", " ", subject).strip()
            subject = subject.replace("\\", "\\\\").replace("<", "&lt;").replace(">", "&gt;")
            changes.append(f"- {subject} (`{sha[:7]}`)")
            if len(changes) >= 60:
                break
        return changes
    except subprocess.CalledProcessError:
        # A first release has no tag yet. Its version changelog is authoritative.
        return []


def build_notes(v, build, commit, group):
    labels = {"android": "Android", "server": "Web / 服务端", "fnos": "飞牛 fnOS",
              "windows": "Windows", "macos": "macOS"}
    changes = version_changes(v, commit, group)
    header = f"### {labels[group]} · v{v} (Build {build})\n\n提交：`{commit[:7]}`"
    if changes:
        header += "\n\n**本版本累计构建变更（最新优先）**\n\n" + "\n".join(changes)
    return header + "\n\n### 版本说明\n\n" + release_notes(v)


def release_body(v, manifest):
    lines = [f"## v{v} 最新平台构建"]
    for group in ACTIVE_GROUPS:
        state = manifest.get("platform_builds", {}).get(group, {})
        if state.get("build_number"):
            labels = {"android": "Android", "server": "Web / 服务端", "fnos": "飞牛 fnOS"}
            lines.append(f"- **{labels[group]}**：Build {state['build_number']} · `{state.get('commit', '')[:7]}`")
    for group in ("server", "android"):
        notes = manifest.get("notes", "") if group == "server" else manifest.get("mobile", {}).get("changelog", "")
        if notes:
            lines.append("\n" + notes)
    return "\n".join(lines)


def print_build_notes():
    notes = build_notes(version(), int(os.environ["GITHUB_RUN_NUMBER"]), os.environ["GITHUB_SHA"], "server")
    print(base64.b64encode(notes.encode("utf-8")).decode("ascii"))


def merge(v, release, previous, selected, root, build, commit, repo):
    """Return merged manifest, preserving unbuilt platform metadata byte-for-byte."""
    code = 1_000_000 + build
    if not 0 < build or code > 2_100_000_000:
        raise ValueError("Invalid build number")
    now = datetime.datetime.now(datetime.timezone.utc).isoformat()
    notes = release_notes(v)
    prefix = f"https://github.com/{repo}/releases/download/v{v}/"
    result = previous.copy()
    result.update({"latest_version": v, "version_name": v,
                   "notes": result.get("notes", notes)})
    result["assets"] = dict(previous.get("assets", {}))
    result["platform_builds"] = dict(previous.get("platform_builds", {}))
    # Migrate metadata from the previous full-manifest format.
    if not result["platform_builds"] and previous.get("build_number", 0) > 0:
        for group in GROUPS:
            if all(k in result["assets"] for k in names(v)[group]):
                result["platform_builds"][group] = {
                    "build_number": previous["build_number"], "commit": previous.get("commit", ""),
                    "published_at": previous.get("published_at", "")}
    if "fnos" not in result["platform_builds"] and all(
        key in result["assets"] for key in names(v)["fnos"]
    ):
        old_server = result["platform_builds"].get("server")
        if old_server:
            result["platform_builds"]["fnos"] = dict(old_server)
    remote = {a["name"]: a for a in release.get("assets", [])}
    semver = [int(n) for n in v.split("-")[0].split(".")]
    legacy_code = semver[0]*100000 + semver[1]*1000 + semver[2]
    # Seed legacy assets when no unified manifest had been published yet.
    for group, mapping in names(v).items():
        if group in selected:
            continue
        for key, name in mapping.items():
            if key in result["assets"]:
                continue
            a = remote.get(name, {})
            digest = (a.get("digest") or "").removeprefix("sha256:")
            if not re.fullmatch("[0-9a-f]{64}", digest) or not a.get("size"):
                continue
            url = prefix + name
            result["assets"][key] = {"name": name, "size": a["size"], "url": url, "sha256": digest}
            if key in CLIENTS and key not in result:
                result[key] = {"version_name": v, "version_code": legacy_code,
                               "build_number": 0, "force": False, "changelog": notes,
                               "sha256": digest, "size_bytes": a["size"],
                               "apk_url": url, "download_url": url}
    for group in selected:
        group_notes = build_notes(v, build, commit, group)
        mapping = names(v)[group]
        if group in ("server", "fnos"):
            # Separate artifact checksums avoid collisions on merged downloads.
            expected = {}
            sums_name = "SHA256SUMS" if group == "server" else "FPK-SHA256SUMS"
            for line in (root / sums_name).read_text().splitlines():
                digest, name = line.split(maxsplit=1)
                expected[name.lstrip("*")] = digest
        for key, name in mapping.items():
            file = root / name
            if not file.is_file() or file.stat().st_size == 0:
                raise ValueError(f"Missing {group} asset: {name}")
            with file.open("rb") as stream:
                digest = hashlib.file_digest(stream, "sha256").hexdigest()
            if group in ("server", "fnos") and expected.get(name) != digest:
                raise ValueError(f"{group} checksum mismatch: {name}")
            url, size = prefix + name, file.stat().st_size
            result["assets"][key] = {"name": name, "size": size, "url": url, "sha256": digest}
            if key in CLIENTS:
                result[key] = {"version_name": v, "version_code": code,
                               "build_number": build, "commit": commit, "force": False,
                               "changelog": group_notes, "sha256": digest, "size_bytes": size,
                               "apk_url": url, "download_url": url}
        result["platform_builds"][group] = {"build_number": build, "commit": commit, "published_at": now}
    # Root fields belong exclusively to the server updater, not the newest APK.
    if "server" in selected:
        result.update({"build_number": build, "version_code": code, "commit": commit,
                       "published_at": now, "notes": build_notes(v, build, commit, "server")})
    else:
        result.setdefault("build_number", 0)
        result.setdefault("version_code", legacy_code)
        result.setdefault("commit", "")
        result.setdefault("published_at", release.get("published_at", ""))
    return result, release_body(v, result)


def selected_release_groups():
    return [g for g in ACTIVE_GROUPS if os.environ.get(g.upper()) == "success"]


def publish():
    v = version()
    release, previous = load_release(v)
    selected = selected_release_groups()
    if "server" in selected and os.getenv("DOCKER") != "success":
        selected.remove("server")
    # Do not advertise FPKs from a server build that cannot be published.
    if "fnos" in selected and "server" not in selected:
        selected.remove("fnos")
    if not selected:
        raise RuntimeError("No successful selected platform")
    if not release and set(selected) != set(ACTIVE_GROUPS):
        raise RuntimeError("A new version tag requires all enabled platforms")
    root = Path("release-assets")
    manifest, notes = merge(v, release, previous, selected, root,
                            int(os.environ["GITHUB_RUN_NUMBER"]), os.environ["GITHUB_SHA"],
                            os.environ["GITHUB_REPOSITORY"])
    # Rebuild the checksum list for all known assets, including untouched ones.
    sums = Path("SHA256SUMS")
    sums.write_text("".join(f"{a['sha256']}  {a['name']}\n"
                            for a in sorted(manifest["assets"].values(), key=lambda a: a["name"])))
    Path("version.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n")
    Path("release-notes.md").write_text(notes, encoding="utf-8")
    files = [str(root / name) for group in selected for name in names(v)[group].values()]
    files.append(str(sums))
    tag = "v" + v
    if release:
        run("gh", "release", "upload", tag, *files, "--clobber")
        run("gh", "release", "upload", tag, "version.json", "--clobber")
        run("gh", "release", "edit", tag, "--notes-file", "release-notes.md")
    else:
        # New tags require all enabled platform artifacts; disabled desktop builds are excluded.
        run("gh", "release", "create", tag, *files, "version.json", "--target", os.environ["GITHUB_SHA"],
            "--title", "月映 · MoonCast " + tag, "--notes-file", "release-notes.md")
    print("Published:", selected)


if __name__ == "__main__":
    {"plan": plan, "publish": publish, "build-notes": print_build_notes}[sys.argv[1]]()
