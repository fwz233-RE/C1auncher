"""Freeze an exclusive reader stage for device distribution.

No credentials, signing or uploads. Old stages are never modified. Complete
corresponding source is published at https://github.com/fwz233-RE/C1auncher;
pass --bundle-source only when an offline source tarball is explicitly needed.
"""
import argparse
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import subprocess
import tarfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
MODULES = {"golang.org/x/image": "v0.45.0", "golang.org/x/sys": "v0.47.0", "golang.org/x/text": "v0.41.0"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--stage", type=Path)
    parser.add_argument("--go", default=shutil.which("go"))
    parser.add_argument("--bundle-source", action="store_true", help="include offline corresponding source tarball in payload")
    args = parser.parse_args()
    if not re.fullmatch(r"\d+\.\d+\.\d+", args.version) or not args.go:
        parser.error("numeric semantic version and Go required")
    build = REPO / "build" / f"book-reader-{args.version}"
    files = {"book-reader": (args.binary or build / "payload/book-reader").read_bytes(),
             "LICENSE": (REPO / "C1ancher/LICENSE").read_bytes(),
             "font-LICENSE.txt": (ROOT / "assets/font-LICENSE.txt").read_bytes()}
    for name in ("README.md", "VALIDATION.md", "THIRD_PARTY_NOTICES.md", "BUILDING.md", "CHANGELOG.md"):
        files[name] = (ROOT / name).read_bytes()
    source = {}
    if args.bundle_source:
        for folder in (ROOT, REPO / "App/c1device"):
            for path in folder.rglob("*"):
                rel = path.relative_to(folder)
                if path.is_symlink():
                    raise ValueError(f"source symlink rejected: {path}")
                if not path.is_file() or any(p in {"build", "assets", "__pycache__", ".git"} or p.startswith("build-") for p in rel.parts):
                    continue
                if path.suffix in {".go", ".md", ".ps1", ".py"} or path.name in {"go.mod", "go.sum"}:
                    source[path.relative_to(REPO).as_posix()] = path.read_bytes()
        for path in (REPO / "LICENSE", REPO / "C1ancher/LICENSE", ROOT / "assets/pkg-font.bin", ROOT / "assets/font-LICENSE.txt", REPO / "C1ancher/src/pkg/font_generated.h", REPO / "C1ancher/third_party/pkg_font/LICENSE.txt"):
            source[path.relative_to(REPO).as_posix()] = path.read_bytes()
    env = dict(os.environ, GOWORK="off", GOFLAGS="", GOTOOLCHAIN="local")
    output = subprocess.check_output([args.go, "list", "-tags", "headless", "-deps", "-test", "-f", "{{with .Module}}{{.Path}} {{.Version}}{{end}}", "./..."], cwd=ROOT, env=env, text=True)
    external = dict(line.split()[:2] for line in output.splitlines() if line.startswith("golang.org/"))
    if external != MODULES:
        raise ValueError(f"dependency set changed; review before release: {external}")
    # Verify the selected downloadable modules, not local c1device replacement.
    goroot = Path(subprocess.check_output([args.go, "env", "GOROOT"], text=True).strip())
    go_license = (goroot / "LICENSE").read_bytes()
    if args.bundle_source:
        source["third-party/licenses/Go-LICENSE.txt"] = go_license
    files["licenses/Go-LICENSE.txt"] = go_license
    dependencies = []
    for module, version in MODULES.items():
        metadata = json.loads(subprocess.check_output([args.go, "mod", "download", "-json", f"{module}@{version}"], cwd=ROOT, env=env, text=True))
        for suffix, key in (("", "Sum"), ("/go.mod", "GoModSum")):
            if f"{module} {version}{suffix} {metadata[key]}" not in (ROOT / "go.sum").read_text():
                raise ValueError(f"dependency checksum missing or changed: {module}")
        if args.bundle_source:
            for key, extension in (("Zip", "zip"), ("GoMod", "mod"), ("Info", "info")):
                source[f"third-party/goproxy/{module}/@v/{version}.{extension}"] = Path(metadata[key]).read_bytes()
        module_dir = Path(metadata["Dir"])
        if (module_dir / "LICENSE").read_bytes() != go_license:
            raise ValueError(f"license changed; review {module}")
        for name in ("LICENSE", "PATENTS"):
            path = module_dir / name
            if path.is_file():
                dest = f"licenses/{module.replace('/', '-')}-{name}.txt"
                files[dest] = path.read_bytes()
                if args.bundle_source:
                    source["third-party/" + dest] = path.read_bytes()
        dependencies.append({k: metadata[k] for k in ("Path", "Version", "Sum", "GoModSum")})
    if args.bundle_source:
        source["third-party/dependencies.json"] = (json.dumps(dependencies, indent=2) + "\n").encode()
        raw = io.BytesIO()
        with tarfile.open(fileobj=raw, mode="w", format=tarfile.GNU_FORMAT) as tar:
            for name, data in sorted(source.items()):
                info = tarfile.TarInfo("source/" + name)
                info.size, info.mode, info.mtime = len(data), 0o644, 0
                tar.addfile(info, io.BytesIO(data))
        files[f"book-reader-source-{args.version}.tar.gz"] = gzip.compress(raw.getvalue(), mtime=0)
    stage = args.stage or build / ("publish-" + time.strftime("%Y%m%d-%H%M%S") + "-license-reviewed")
    stage.mkdir(parents=True, exist_ok=False)
    report = []
    for name, data in sorted(files.items()):
        path = stage / "payload" / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
        path.chmod(0o755 if name == "book-reader" else 0o644)
        report.append({"path": name, "bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()})
    (stage / "payload-hashes.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    if args.bundle_source:
        (stage / "source-files.json").write_text(json.dumps(sorted(source), indent=2) + "\n", encoding="utf-8")
    print(stage)
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
