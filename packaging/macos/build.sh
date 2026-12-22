#!/usr/bin/env bash
# Native macOS package builder. Run on the target architecture; users need no toolchain.
set -euo pipefail
here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
root="$(CDPATH= cd -- "$here/../.." && pwd)"
arch="$(uname -m)"
case "$arch" in x86_64) label=amd64 ;; arm64) label=arm64 ;; *) echo "Unsupported macOS architecture: $arch" >&2; exit 1 ;; esac
out="${1:-$here/dist}"
out="$(mkdir -p "$out" && cd "$out" && pwd)"
payload="$out/FeatherAgent"
stage="$out/.FeatherAgent-stage-$$"
archive="$out/featheragent-darwin-$label.zip"
rm -rf "$stage" "$payload"
mkdir -p "$stage/bin" "$stage/share/ddgs"
(
  cd "$root"
  test "$(go env GOOS)/$(go env GOARCH)" = "darwin/$label" || { echo "Native Go toolchain target mismatch" >&2; exit 1; }
  go build -trimpath -ldflags='-s -w' -o "$stage/bin/featheragent" ./cmd/featheragent
  cp internal/skills/bundled/featheragent/SKILL.md "$stage/FeatherAgent-SKILL.md"
  cargo build --manifest-path integrations/rtk/Cargo.toml --release --locked --bin feather-rtk
)
cp "$root/integrations/rtk/target/release/feather-rtk" "$stage/bin/feather-rtk"
cp "$root/integrations/ddgs/ddgs_bridge.py" "$root/integrations/ddgs/requirements.txt" "$root/integrations/ddgs/requirements.lock" "$root/integrations/ddgs/setup.sh" "$stage/share/ddgs/"
cp "$root/LICENSE" "$stage/LICENSE"
cp "$root/THIRD_PARTY_NOTICES.md" "$stage/THIRD_PARTY_NOTICES.md"
mkdir -p "$stage/share/licenses/featherbrowser"
cp "$root/internal/featherbrowser/LICENSE" "$root/internal/featherbrowser/THIRD_PARTY_NOTICES.md" "$root/internal/featherbrowser/UPSTREAM.md" "$stage/share/licenses/featherbrowser/"
cp -R "$root/internal/featherbrowser/licenses" "$stage/share/licenses/featherbrowser/"
cp "$root/README.md" "$stage/README.md"
cp "$root/SERVICE.md" "$stage/SERVICE.md"
cp "$root/PROTOCOL.md" "$stage/PROTOCOL.md"
cp "$root/CHANGELOG.md" "$stage/CHANGELOG.md"
cp "$root"/RELEASE_NOTES_v*.md "$stage/"
cp "$root/integrations/rtk/LICENSE" "$stage/LICENSE-rtk"
cp "$root/integrations/rtk/ATTRIBUTION.md" "$stage/rtk-ATTRIBUTION.md"
chmod 755 "$stage/bin/featheragent" "$stage/bin/feather-rtk"
cat > "$stage/install.sh" <<'INSTALL'
#!/usr/bin/env bash
set -euo pipefail
here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
prefix="${FEATHERAGENT_PREFIX:-$HOME/.local}"
bin="$prefix/bin"
lib="$prefix/lib/featheragent"
mkdir -p "$bin" "$lib"
stage="$(mktemp -d "${TMPDIR:-/tmp}/featheragent-install.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
# Preserve user data before replacing application-owned payload.
for name in config credentials.json memory sessions usage .featheragent; do
  if [ -e "$lib/$name" ]; then mkdir -p "$stage/$name.parent"; mv "$lib/$name" "$stage/$name.parent/$name"; fi
done
cp -R "$here/bin" "$here/share" "$lib/"
cp "$here/LICENSE" "$here/THIRD_PARTY_NOTICES.md" "$here/README.md" "$here/SERVICE.md" "$here/PROTOCOL.md" "$here/CHANGELOG.md" "$lib/"
cp "$here"/RELEASE_NOTES_v*.md "$lib/"
[ ! -f "$here/LICENSE-rtk" ] || cp "$here/LICENSE-rtk" "$lib/"
[ ! -f "$here/rtk-ATTRIBUTION.md" ] || cp "$here/rtk-ATTRIBUTION.md" "$lib/"
for name in config credentials.json memory sessions usage .featheragent; do
  saved="$stage/$name.parent/$name"
  if [ -e "$saved" ]; then rm -rf "$lib/$name"; mv "$saved" "$lib/$name"; fi
done
cat > "$bin/featheragent" <<'WRAPPER'
#!/usr/bin/env bash
set -euo pipefail
bin_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
root="$(CDPATH= cd -- "$bin_dir/../lib/featheragent" && pwd)"
export FEATHERAGENT_RTK_BIN="$root/bin/feather-rtk"
if [ -x "$root/share/ddgs/.venv/bin/python" ]; then
  export FEATHERAGENT_DDGS_PYTHON="$root/share/ddgs/.venv/bin/python"
  export FEATHERAGENT_DDGS_SCRIPT="$root/share/ddgs/ddgs_bridge.py"
fi
exec "$root/bin/featheragent" "$@"
WRAPPER
chmod 755 "$bin/featheragent"
if [ -x "$lib/share/ddgs/.venv/bin/python" ] && "$lib/share/ddgs/.venv/bin/python" -c 'import ddgs,trafilatura' >/dev/null 2>&1; then
  echo 'DDGS environment already available.'
else
  echo 'DDGS is optional and not provisioned. For web search run:'
  echo "  bash '$lib/share/ddgs/setup.sh'"
fi
case ":${PATH:-}:" in *":$bin:"*) ;; *) echo "Add this line to your shell profile to use FeatherAgent: export PATH=\"$bin:\$PATH\"" ;; esac
echo "Installed FeatherAgent under $prefix (user-local)."
INSTALL
cat > "$stage/uninstall.sh" <<'UNINSTALL'
#!/usr/bin/env bash
set -euo pipefail
prefix="${FEATHERAGENT_PREFIX:-$HOME/.local}"
lib="$prefix/lib/featheragent"
if [ -d "$lib" ]; then
  echo "Removing binaries from $lib. Configuration, credentials and user data stored outside this directory are untouched."
  echo "Data inside the install directory will be removed; back it up before proceeding if needed."
  rm -rf "$lib"
fi
rm -f "$prefix/bin/featheragent"
echo "Remove the FeatherAgent PATH line from your shell profile if you added one."
UNINSTALL
chmod 755 "$stage/install.sh" "$stage/uninstall.sh"
cat > "$stage/README-macos.txt" <<'DOC'
FeatherAgent for macOS (native architecture)
Run ./install.sh; default install is ~/.local, no sudo or developer tools required.
Optional FEATHERAGENT_PREFIX changes that prefix. Add ~/.local/bin (or the prefix/bin)
to PATH by adding the printed export line to your shell profile; installer never edits it.
Run featheragent desktop for the graphical interface (uses the system WKWebView and a
logged-in graphical session); featheragent launches the terminal interface.
DDGS web search is optional. Run share/ddgs/setup.sh with Python 3.10+ to enable it.
Upgrade by rerunning the installer; it preserves config, credentials, sessions and memory.
Run ./uninstall.sh to remove installed app files; back up anything stored inside the
installation directory first. Remove the PATH line manually if you added it.

Archives are unsigned. macOS Gatekeeper may warn or block the executable depending
on download quarantine and local policy. Do not disable Gatekeeper or lower security
settings. Obtain binaries from a trusted source and use Apple's normal per-file
Open Anyway procedure only if you have independently verified the package.
DOC
mv "$stage" "$payload"
rm -f "$archive"
(cd "$out" && ditto -c -k --sequesterRsrc --keepParent FeatherAgent "$archive")
shasum -a 256 "$archive" > "$archive.sha256"
echo "Created $archive for macOS $label"
