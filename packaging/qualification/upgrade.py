"""Exercise a native candidate archive against pinned, published legacy payloads."""
import argparse
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import zipfile

ASSETS = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "14d8bfee0733eafa0dfcd18364632cbd379edc5775cebece70bf7addaa6499d4"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "4794bceb7d92b44dc3e9da4a7daddb229fcdfc39f063a7bba732dad2de840de5"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "3b5cf4a695ec66969338a4b6852177f48b153d9a13262b0ed4e76d410fa25b15"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "6afcc71bd6cb335ae1ac30f0a14ae33aaeb1349ce4668fa5d80725c46ffda450"),
}


ASSETS_070 = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "29986fb8cc06cd306a77a3c5626bc9ec293e044ed318a6130729b754ccfe6ed7"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "f09cfe20332899900b716865d31d689c1a06fd9205ae8c979e126382c08ab04d"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "9d2bde5b00d86fe4a86a9934a423733c4b920974dc16fae80e5cc79bcb0d38d7"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "966709d2299d9f056e91357c330073a0673fedf5ddcca59dcaaba36d8fe040cd"),
}


ASSETS_061 = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "157fcc1d66fdf799f4d0da3790fffe19369e126ed4bd7eaaaece40a233d3357d"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "02a624fb56ea0b7ca86f8850d0cd58a280a7401c7510a471e57352f0f5bc2bc8"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "192cf657732467a6f5dfd83c63a510a07702e9a25ff035312ae374c37ce5948e"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "c0f6b20c45ff81823833f92a4c4045c081e35566b964efb06c9b8119fce1a3a6"),
}


ASSETS_071 = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "2198505ba3f2beb13b17a3e7595a6733b9b7e092f1772eff928f0fc8c9c705dc"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "138815fc3951774a2587f3ef0d3c482a8d44a1fb0dae34a857023226baacdaa1"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "df3cba748da64217930305b2592c635bcb2a0f375e49e62181c7700a83e68340"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "13513f104c26ce98e56d0c03f8d8b5d94ce29b74a7f226e585b7ebffdb75899c"),
}


ASSETS_072 = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "b45654f79761a66583ccff8dcdbeb4380653143f53c680306e8285bbc1521cc6"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "ed9fd43b6ac124acbe468ea00f958ea784ef650d853024f424de33c401e7822d"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "4fcaa61cc5571e96ed347bfa2d999da48e8d0c3a40d20c8c707c6d25ec24377a"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "2c267ff5374e071646a95da25a3daceb24d3a81750dd5722f8fdb96dec9327e4"),
}

ASSETS_080 = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "04cb318c06a162c602112eb58b32e0b57bed4927115480ce26bb22378e46445a"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "8e2d09903f42e319d947e34d30fd45f0e80ed12f8236dad0de0f461bf57932fa"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "e6f3931c6531644ff84b18ee907be0b98ea63b7b171689b907895f6fbdda213f"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "0fa9eecc10365cdc1d45a8504ba460147fde28348e746a015ac456ec537de001"),
}


ASSETS_090 = {
    "linux-amd64": ("featheragent-linux-amd64.tar.gz", "9e68051818f7463395b5589d209f32182b49655e1b04482dfb1cb03fe4fe21e5"),
    "windows-amd64": ("FeatherAgent-windows-amd64.zip", "ea8b99c702a38441e86cb7ddd40ffae97d46fff97aa52ddac94218d6cffe7a06"),
    "darwin-amd64": ("featheragent-darwin-amd64.zip", "10df8eb0ff20dd6ecc7d0f112a02fccee12723215f4530d609b8aab0d6511a29"),
    "darwin-arm64": ("featheragent-darwin-arm64.zip", "48b49beb6efa2ffeaca9e3a3ec4ae520104bc951e403637ad0a1c7d5f4daaaa6"),
}

def run(args, env=None):
    print("+", *map(str, args), flush=True)
    try:
        return subprocess.check_output(list(map(str, args)), env=env, text=True, stderr=subprocess.STDOUT, timeout=600)
    except subprocess.CalledProcessError as exc:
        print(exc.output, flush=True)
        raise


def extract(archive, target, platform):
    target.mkdir()
    if platform.startswith("linux"):
        run(["tar", "-xzf", archive, "-C", target])
    elif platform.startswith("darwin"):
        run(["ditto", "-x", "-k", archive, target])
    else:
        shutil.unpack_archive(archive, target)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("platform", choices=ASSETS)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("--old-archive", type=Path, help="Use an already downloaded previous-release archive")
    parser.add_argument("--old-version", choices=("v0.6.0", "v0.6.1", "v0.7.0", "v0.7.1", "v0.7.2", "v0.8.0", "v0.9.0"), default="v0.6.0")
    args = parser.parse_args()
    assets = {"v0.6.0": ASSETS, "v0.6.1": ASSETS_061, "v0.7.0": ASSETS_070, "v0.7.1": ASSETS_071, "v0.7.2": ASSETS_072, "v0.8.0": ASSETS_080, "v0.9.0": ASSETS_090}[args.old_version]
    name, expected = assets[args.platform]
    with tempfile.TemporaryDirectory(prefix="featheragent-upgrade-") as tmp:
        root = Path(tmp)
        old = args.old_archive
        if old is None:
            run(["gh", "release", "download", args.old_version, "--repo", os.environ["GITHUB_REPOSITORY"],
                 "--pattern", name, "--dir", root])
            old = root / name
        digest = hashlib.sha256(old.read_bytes()).hexdigest()
        if digest != expected:
            raise RuntimeError(f"{args.old_version} digest mismatch: {digest}")
        candidate = args.candidate.resolve()
        checksum = hashlib.sha256(candidate.read_bytes()).hexdigest()
        print(f"Candidate SHA-256: {checksum}  {candidate.name}", flush=True)
        extract(old, root / "old", args.platform)
        extract(candidate, root / "new", args.platform)
        env = os.environ.copy()
        prefix = root / "install path"
        user = root / "user data"
        user.mkdir()
        env["FEATHERAGENT_CONFIG_HOME"] = str(user)
        env["FEATHERAGENT_PREFIX"] = str(prefix)
        (user / "sentinel").write_text("user-data", encoding="utf-8")
        windows = args.platform.startswith("windows")
        linux = args.platform.startswith("linux")
        if windows:
            old_pkg = root / "old" / "FeatherAgent"
            new_pkg = root / "new" / "FeatherAgent"
            ps = ["powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File"]
            run([*ps, old_pkg / "install.ps1", "-Archive", old, "-InstallDir", prefix, "-NoPath"], env)
            exe = prefix / "featheragent.exe"
            install = [*ps, new_pkg / "install.ps1", "-Archive", candidate, "-InstallDir", prefix, "-NoPath"]
            uninstall = [*ps, new_pkg / "uninstall.ps1", "-InstallDir", prefix]
            data_dir = prefix
        else:
            old_pkg = root / "old" / ("featheragent" if linux else "FeatherAgent")
            new_pkg = root / "new" / ("featheragent" if linux else "FeatherAgent")
            run(["bash", old_pkg / "install.sh"], env)
            data_dir = prefix / "lib" / "featheragent"
            exe = prefix / "bin" / "featheragent"
            install = ["bash", new_pkg / "install.sh"]
            uninstall = ["bash", new_pkg / "uninstall.sh"]
        version = run([exe, "--version"], env).strip()
        if version != args.old_version:
            raise RuntimeError(f"Unexpected old version: {version}")
        (data_dir / "credentials.json").write_text("credential-sentinel", encoding="utf-8")
        (data_dir / "sessions").mkdir()
        (data_dir / "sessions" / "sentinel").write_text("session-sentinel", encoding="utf-8")
        run(install, env)
        if not windows:
            exe = prefix / "bin" / "featheragent"
        if run([exe, "--version"], env).strip() != "v0.9.1":
            raise RuntimeError("Candidate version mismatch")
        run([exe, "--help"], env)
        for path, value in ((data_dir / "credentials.json", "credential-sentinel"),
                            (data_dir / "sessions" / "sentinel", "session-sentinel")):
            if path.read_text(encoding="utf-8") != value:
                raise RuntimeError(f"Upgrade lost {path.name}")
        if windows:
            # A malformed package must not overwrite reserved user data.
            bad = root / "reserved-path.zip"
            shutil.copyfile(candidate, bad)
            with zipfile.ZipFile(bad, "a") as archive:
                archive.writestr("FeatherAgent/config", "unexpected")
            result = subprocess.run(list(map(str, [*ps, new_pkg / "install.ps1", "-Archive", bad,
                                                   "-InstallDir", prefix, "-NoPath"])),
                                    env=env, capture_output=True, text=True, timeout=600)
            if result.returncode == 0 or (data_dir / "credentials.json").read_text(encoding="utf-8") != "credential-sentinel":
                raise RuntimeError("Reserved-path upgrade did not fail safely")
        rtk = (data_dir if windows else data_dir / "bin") / ("feather-rtk.exe" if windows else "feather-rtk")
        if not rtk.is_file():
            raise RuntimeError("RTK companion missing")
        for path in ("THIRD_PARTY_NOTICES.md", "share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md"):
            if not (data_dir / path).is_file():
                raise RuntimeError(f"Missing notice: {path}")
        run(uninstall, env)
        if exe.exists() or (user / "sentinel").read_text(encoding="utf-8") != "user-data":
            raise RuntimeError("Uninstall failed or removed external user data")
        print(f"PASS: published {args.old_version} payload upgraded to v0.9.1 and uninstalled", flush=True)


if __name__ == "__main__":
    main()
