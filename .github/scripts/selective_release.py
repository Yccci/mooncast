"""Select changed MoonCast platforms and merge only successfully built release assets."""
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

GROUPS = ("android", "windows", "macos", "server")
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
                   "fnos-x86": f"mooncast_{v}_x86.fpk",
                   "fnos-arm": f"mooncast_{v}_arm.fpk",
                   "docker-kit": f"mooncast-v{v}-docker-kit.zip"},
    }


def affected(path, group):
    if path in SHARED or path.startswith(("assets/", ".github/scripts/")) or path == ".github/workflows/auto-release.yml":
        return True
    if group == "android":
        return path.startswith("android/") or path == ".github/workflows/release-android.yml"
    if group in ("windows", "macos"):
        return path.startswith("desktop/") or path == f".github/workflows/release-{group}.yml"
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


def plan():
    v = version()
    release, previous = load_release(v)
    target = os.getenv("TARGET", "all") or "all"
    manual = os.getenv("EVENT") == "workflow_dispatch"
    head, before = os.environ["GITHUB_SHA"], os.getenv("BEFORE", "")
    selected = {}
    for group in GROUPS:
        group_state = previous.get("platform_builds", {}).get(group, {})
        baseline = group_state.get("commit")
        # Compatibility with the initial unified manifest.
        if not baseline and previous.get("build_number", 0) > 0 and all(
            key in previous.get("assets", {}) for key in names(v)[group]
        ):
            if not previous.get("platform_builds"):
                baseline = previous.get("commit")
        paths = changed_since(baseline or before, head)
        selected[group] = (
            not release or
            (target in ("all", group) or (target == "desktop" and group in ("windows", "macos"))
             if manual else paths is None or any(affected(p, group) for p in paths))
        )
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
        mapping = names(v)[group]
        if group == "server":
            # Server package checksums were generated by its build job.
            run("sha256sum", "--version")
            expected = {}
            for line in (root / "SHA256SUMS").read_text().splitlines():
                digest, name = line.split(maxsplit=1)
                expected[name.lstrip("*")] = digest
        for key, name in mapping.items():
            file = root / name
            if not file.is_file() or file.stat().st_size == 0:
                raise ValueError(f"Missing {group} asset: {name}")
            with file.open("rb") as stream:
                digest = hashlib.file_digest(stream, "sha256").hexdigest()
            if group == "server" and expected.get(name) != digest:
                raise ValueError(f"Server checksum mismatch: {name}")
            url, size = prefix + name, file.stat().st_size
            result["assets"][key] = {"name": name, "size": size, "url": url, "sha256": digest}
            if key in CLIENTS:
                result[key] = {"version_name": v, "version_code": code,
                               "build_number": build, "commit": commit, "force": False,
                               "changelog": notes, "sha256": digest, "size_bytes": size,
                               "apk_url": url, "download_url": url}
        result["platform_builds"][group] = {"build_number": build, "commit": commit, "published_at": now}
    # Root fields belong exclusively to the server updater, not the newest APK.
    if "server" in selected:
        result.update({"build_number": build, "version_code": code, "commit": commit,
                       "published_at": now, "notes": notes})
    else:
        result.setdefault("build_number", 0)
        result.setdefault("version_code", legacy_code)
        result.setdefault("commit", "")
        result.setdefault("published_at", release.get("published_at", ""))
    return result, notes


def publish():
    v = version()
    release, previous = load_release(v)
    selected = [g for g in GROUPS if os.environ.get(g.upper()) == "success"]
    if "server" in selected and os.getenv("DOCKER") != "success":
        selected.remove("server")
    if not selected:
        raise RuntimeError("No successful selected platform")
    if not release and set(selected) != set(GROUPS):
        raise RuntimeError("A new version tag requires all platforms")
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
    else:
        # New tags are not visible until every platform and the manifest are uploaded.
        run("gh", "release", "create", tag, *files, "version.json", "--target", os.environ["GITHUB_SHA"],
            "--title", "月映 · MoonCast " + tag, "--notes-file", "release-notes.md")
    print("Published:", selected)


if __name__ == "__main__":
    {"plan": plan, "publish": publish}[sys.argv[1]]()
