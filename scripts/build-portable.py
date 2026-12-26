"""Build the standalone Windows x64 Fusion executable from pinned release artifacts."""
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import urllib.request
import zipfile

ROOT = Path(__file__).resolve().parents[1]
RUNTIME = ROOT / "internal/providers/python-win-amd64.zip"
OUTPUT = ROOT / "dist/fusion-windows-amd64.exe"
PYTHON_URL = "https://www.python.org/ftp/python/3.14.6/python-3.14.6-embed-amd64.zip"
PYTHON_SHA256 = "df901e84a896ff1ee720ad03377e0c8d8c2244fda79808aeeaff6316df1cb75c"


def prepare(folder):
    # Never copy the developer's site-packages, user config or API tokens.
    runtime = folder / "python.zip"
    with urllib.request.urlopen(PYTHON_URL, timeout=90) as response:
        data = response.read()
    if hashlib.sha256(data).hexdigest() != PYTHON_SHA256:
        raise RuntimeError("Unexpected CPython runtime checksum")
    runtime.write_bytes(data)
    subprocess.run([
        sys.executable, "-I", "-m", "pip", "download", "--disable-pip-version-check",
        "--only-binary=:all:", "--require-hashes", "--no-deps",
        "--platform", "win_amd64", "--python-version", "3.14", "--implementation", "cp",
        "-r", str(ROOT / "scripts/portable-requirements.txt"), "-d", str(folder),
    ], check=True)
    # python314._pth isolates sys.path to the embedded stdlib and this directory.
    # Preserve upstream license files and package metadata alongside the modules.
    packed = folder / "bundle.zip"
    with zipfile.ZipFile(packed, "w") as dest:
        for archive in [runtime, *sorted(folder.glob("*.whl"))]:
            with zipfile.ZipFile(archive) as src:
                for item in src.infolist():
                    if item.is_dir():
                        continue
                    name = item.filename
                    if name in dest.NameToInfo:
                        raise ValueError("Duplicate runtime member: " + name)
                    dest.writestr(zipfile.ZipInfo(name), src.read(item), zipfile.ZIP_DEFLATED)
    packed.replace(RUNTIME)


def main():
    if sys.platform != "win32":
        raise SystemExit("Run this Windows release build on Windows x64.")
    OUTPUT.parent.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=OUTPUT.parent) as tmp:
        prepare(Path(tmp))
    env = dict(os.environ, CGO_ENABLED="0", GOOS="windows", GOARCH="amd64")
    subprocess.run(["go", "test", "-tags", "portable", "-count=1", "./..."],
                   cwd=ROOT, env=env, check=True)
    subprocess.run(["go", "build", "-tags", "portable", "-trimpath", "-buildvcs=false",
                    "-ldflags=-s -w", "-o", str(OUTPUT), "./cmd/fusion"],
                   cwd=ROOT, env=env, check=True)
    digest = hashlib.sha256(OUTPUT.read_bytes()).hexdigest()
    OUTPUT.with_suffix(".exe.sha256").write_text(f"{digest}  {OUTPUT.name}\n", encoding="ascii")
    print(f"{OUTPUT} ({OUTPUT.stat().st_size / 1048576:.1f} MiB)\nSHA256 {digest}")


if __name__ == "__main__":
    main()
