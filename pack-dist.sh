#!/usr/bin/env bash
# Assembles a self-contained, precompiled FeatherAgent distribution for
# Arch Linux x86-64 under dist/featheragent/. No compilers or language
# toolchains are needed on the target machine. Repeated runs replace only the
# distribution directory; installed user data is never touched.
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
out="$here/dist/featheragent"

if [ ! -x "$here/bin/featheragent" ]; then
  echo "bin/featheragent missing; run ./setup.sh first" >&2
  exit 1
fi

# The intended release version comes from the application source, so a stale
# ignored build artifact can never be packaged under a different release.
intended_version="$(awk -F'"' '/^const version = "/ { print $2; exit }' "$here/cmd/featheragent/main.go")"
if [ -z "$intended_version" ]; then
  echo "could not read release version from cmd/featheragent/main.go" >&2
  exit 1
fi
intended_rtk_version="$(awk '
  /^\[package\]$/ { in_package = 1; next }
  /^\[/ { in_package = 0 }
  in_package && /^version = "/ { split($0, parts, "\""); print parts[2]; exit }
' "$here/integrations/rtk/Cargo.toml")"
if [ -z "$intended_rtk_version" ]; then
  echo "could not read feather-rtk version from integrations/rtk/Cargo.toml" >&2
  exit 1
fi

check_binary_versions() {
  local stage="$1" app_binary="$2" rtk_binary="$3"
  local app_version rtk_version
  app_version="$("$app_binary" --version 2>/dev/null || true)"
  if [ "$app_version" != "$intended_version" ]; then
    echo "$stage featheragent reports version '${app_version:-unknown}', expected $intended_version; rebuild with ./setup.sh" >&2
    exit 1
  fi
  rtk_version="$("$rtk_binary" --version 2>/dev/null || true)"
  if [ "$rtk_version" != "feather-rtk $intended_rtk_version" ]; then
    echo "$stage feather-rtk reports version '${rtk_version:-unknown}', expected feather-rtk $intended_rtk_version; rebuild with ./setup.sh" >&2
    exit 1
  fi
}

# Preflight every required component before replacing an existing distribution,
# so a failed packaging run never leaves a half-written package behind.
check_binary_versions "source" "$here/bin/featheragent" "$here/integrations/rtk/target/release/feather-rtk"

for required in \
  integrations/rtk/target/release/feather-rtk \
  integrations/rtk/LICENSE \
  integrations/rtk/ATTRIBUTION.md \
  integrations/ddgs/ddgs_bridge.py \
  integrations/ddgs/requirements.txt \
  integrations/ddgs/requirements.lock \
  integrations/ddgs/setup.sh \
  integrations/ddgs/.venv/bin/python \
  THIRD_PARTY_NOTICES.md \
  internal/featherbrowser/THIRD_PARTY_NOTICES.md \
  internal/featherbrowser/LICENSE \
  internal/featherbrowser/licenses; do
  if [ ! -e "$here/$required" ]; then
    echo "required component missing: $required (run ./setup.sh)" >&2
    exit 1
  fi
done

rm -rf "$out"
mkdir -p "$out/bin" "$out/share"

cp "$here/bin/featheragent" "$out/bin/featheragent"
cp "$here/internal/skills/bundled/featheragent/SKILL.md" "$out/FeatherAgent-SKILL.md"
cp "$here/LICENSE" "$here/THIRD_PARTY_NOTICES.md" "$out/"
cp "$here/README.md" "$here/SERVICE.md" "$here/PROTOCOL.md" "$out/"
mkdir -p "$out/share/licenses/featherbrowser"
cp "$here/internal/featherbrowser/LICENSE" "$here/internal/featherbrowser/THIRD_PARTY_NOTICES.md" "$out/share/licenses/featherbrowser/"
cp -R "$here/internal/featherbrowser/licenses" "$out/share/licenses/featherbrowser/"
cp "$here/internal/featherbrowser/UPSTREAM.md" "$out/share/licenses/featherbrowser/"
cp "$here"/RELEASE_NOTES_v*.md "$out/"
cp "$here/LIVE_BENCHMARK.md" "$here/TOKEN_BENCHMARK.md" "$here/TUI_BENCHMARK.md" "$here/CHANGELOG.md" "$out/"

# RTK companion binary is required by the self-contained distribution.
if [ ! -x "$here/integrations/rtk/target/release/feather-rtk" ]; then
  echo "required component missing: integrations/rtk/target/release/feather-rtk (run ./setup.sh with Cargo installed)" >&2
  exit 1
fi
cp "$here/integrations/rtk/target/release/feather-rtk" "$out/bin/feather-rtk"
check_binary_versions "packaged" "$out/bin/featheragent" "$out/bin/feather-rtk"
cp "$here/integrations/rtk/LICENSE" "$out/LICENSE-rtk"
cp "$here/integrations/rtk/ATTRIBUTION.md" "$out/rtk-ATTRIBUTION.md"

# DDGS integration: bridge script and pinned requirements. The interpreter
# environment is bundled when already provisioned (same platform, so it is
# relocatable); the installer recreates it otherwise.
mkdir -p "$out/share/ddgs"
for required in \
  ddgs_bridge.py requirements.txt requirements.lock setup.sh \
  .venv/bin/python; do
  if [ ! -e "$here/integrations/ddgs/$required" ]; then
    echo "required component missing: integrations/ddgs/$required (run ./setup.sh)" >&2
    exit 1
  fi
done
cp "$here/integrations/ddgs/ddgs_bridge.py" "$out/share/ddgs/"
cp "$here/integrations/ddgs/requirements.txt" "$out/share/ddgs/"
cp "$here/integrations/ddgs/requirements.lock" "$out/share/ddgs/"
cp "$here/integrations/ddgs/setup.sh" "$out/share/ddgs/"
cp -a "$here/integrations/ddgs/.venv" "$out/share/ddgs/.venv"

# Installer and entry-point launcher. Both resolve bundled components relative
# to their own location, never the caller's working directory.
cat >"$out/install.sh" <<'EOF'
#!/usr/bin/env bash
# FeatherAgent installer (Arch Linux x86-64). One command, idempotent:
#   ./install.sh
# Existing configuration, credentials, memories and sessions are preserved.
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
prefix="${FEATHERAGENT_PREFIX:-$HOME/.local}"
bin_dir="$prefix/bin"
lib_dir="$prefix/lib/featheragent"

if [ "$(uname -s)" != Linux ] || [ "$(uname -m)" != x86_64 ]; then
  echo "This distribution targets Arch Linux x86-64." >&2
  exit 1
fi

need_packages=()
command -v python3 >/dev/null 2>&1 || need_packages+=(python)
command -v tar >/dev/null 2>&1 || need_packages+=(tar)

# The graphical client links GTK4/WebKitGTK 6 dynamically. On Arch, verify the
# runtime packages before installing; on other distributions check the loader.
gui_packages=(gtk4 webkitgtk-6.0 libsoup3 libsecret graphene vulkan-icd-loader)
if command -v pacman >/dev/null 2>&1; then
  for pkg in "${gui_packages[@]}"; do
    pacman -Q "$pkg" >/dev/null 2>&1 || need_packages+=("$pkg")
  done
else
  missing_libs="$(ldd "$here/bin/featheragent" 2>/dev/null | awk '/not found/{print $1}' || true)"
  if [ -n "$missing_libs" ]; then
    echo "Missing graphical runtime libraries: $missing_libs" >&2
    echo "Install GTK4 and WebKitGTK 6 runtime packages for your distribution and rerun." >&2
    exit 1
  fi
fi

if [ "${#need_packages[@]}" -gt 0 ]; then
  echo "Missing platform dependencies: ${need_packages[*]}"
  if command -v pacman >/dev/null 2>&1; then
    printf 'Install them with pacman now? [y/N] '
    read -r answer || answer=""
    case "$answer" in
      y | Y)
        if [ "$(id -u)" -eq 0 ]; then
          pacman -S --needed --noconfirm "${need_packages[@]}"
        elif command -v sudo >/dev/null 2>&1; then
          sudo pacman -S --needed --noconfirm "${need_packages[@]}"
        else
          echo "Need root or sudo to install: ${need_packages[*]}" >&2
          exit 1
        fi
        ;;
      *)
        echo "Cannot continue without: ${need_packages[*]}" >&2
        exit 1
        ;;
    esac
  else
    echo "Cannot continue without: ${need_packages[*]}" >&2
    exit 1
  fi
fi

mkdir -p "$bin_dir" "$lib_dir"
rm -rf "$lib_dir/bin" "$lib_dir/share" "$lib_dir/LICENSE" "$lib_dir/LICENSE-rtk" "$lib_dir/rtk-ATTRIBUTION.md" "$lib_dir/README.md"
cp -a "$here/bin" "$here/share" "$lib_dir/"
cp "$here/LICENSE" "$here/THIRD_PARTY_NOTICES.md" "$here/README.md" "$here/SERVICE.md" "$here/PROTOCOL.md" "$lib_dir/"
cp "$here/uninstall.sh" "$lib_dir/"
cp "$here"/RELEASE_NOTES_v*.md "$lib_dir/"
cp "$here/LIVE_BENCHMARK.md" "$here/TOKEN_BENCHMARK.md" "$here/TUI_BENCHMARK.md" "$here/CHANGELOG.md" "$lib_dir/"
[ -f "$here/LICENSE-rtk" ] && cp "$here/LICENSE-rtk" "$lib_dir/"
[ -f "$here/rtk-ATTRIBUTION.md" ] && cp "$here/rtk-ATTRIBUTION.md" "$lib_dir/"

cat >"$bin_dir/featheragent" <<'WRAP'
#!/usr/bin/env bash
# FeatherAgent launcher: resolves bundled components from its own location.
set -euo pipefail
root="$(CDPATH= cd -- "$(dirname -- "$(readlink -f "$0")")/../lib/featheragent" && pwd)"
# Credentials are loaded by the binary's safe parser, never by sourcing this
# file in the launcher's shell. Existing environment variables keep priority.
[ -x "$root/bin/feather-rtk" ] && export FEATHERAGENT_RTK_BIN="$root/bin/feather-rtk"
if [ -x "$root/share/ddgs/.venv/bin/python" ]; then
  export FEATHERAGENT_DDGS_PYTHON="$root/share/ddgs/.venv/bin/python"
  export FEATHERAGENT_DDGS_SCRIPT="$root/share/ddgs/ddgs_bridge.py"
fi
exec "$root/bin/featheragent" "$@"
WRAP
chmod 0755 "$bin_dir/featheragent"

# Provision the DDGS interpreter environment (pinned, isolated, per-user).
# A bundled environment is reused only when its interpreter and packages
# actually work on this machine; otherwise it is rebuilt from pinned
# requirements (for example after a Python minor-version upgrade).
ddgs_env="$lib_dir/share/ddgs/.venv"
if [ -x "$ddgs_env/bin/python" ] && "$ddgs_env/bin/python" -c 'import ddgs, trafilatura' >/dev/null 2>&1; then
  echo "DDGS environment bundled"
else
  echo "Provisioning DDGS environment..."
  rm -rf "$ddgs_env"
  bash "$lib_dir/share/ddgs/setup.sh"
fi

echo "FeatherAgent installed. Run: featheragent"
echo "If 'featheragent' is not found, add $bin_dir to your PATH."
EOF
chmod 0755 "$out/install.sh"

cat >"$out/uninstall.sh" <<'EOF'
#!/usr/bin/env bash
# FeatherAgent uninstaller (Linux). Removes installed application files while
# preserving configuration, credentials and user data stored outside the
# install lib directory.
set -euo pipefail
prefix="${FEATHERAGENT_PREFIX:-$HOME/.local}"
lib_dir="$prefix/lib/featheragent"
if [ -d "$lib_dir" ]; then
  echo "Removing installed FeatherAgent files from $lib_dir."
  echo "Data stored inside that directory is removed; user configuration under the configuration directory is preserved."
  rm -rf "$lib_dir"
fi
rm -f "$prefix/bin/featheragent"
echo "FeatherAgent uninstalled. Remove any PATH line you added if needed."
EOF
chmod 0755 "$out/uninstall.sh"

cat >"$out/INSTALL.md" <<'EOF'
# FeatherAgent — Linux x86-64

Self-contained precompiled distribution. No Go, Rust, Node.js or Python
package installs are required for the core application. MIT, Apache-2.0 and
embedded FeatherBrowser dependency notices/licenses are included under
THIRD_PARTY_NOTICES.md and share/licenses/featherbrowser/.

## Install (one command)

    ./install.sh

The installer checks platform dependencies (Python 3.10+ for optional legacy
DDGS tooling, GTK4/WebKitGTK 6 and related graphical runtime libraries) and
asks before using pacman. Everything else is bundled. Re-running the installer
upgrades FeatherAgent and preserves your configuration, credentials, memories
and sessions. Run `./uninstall.sh` from the package (or the installed
`$prefix/lib/featheragent/uninstall.sh`) to remove installed application files;
configuration and user data stored outside the install directory are kept.

Then run:

    featheragent setup   # one-time interactive configuration
    featheragent desktop # graphical interface (needs a display session)
    featheragent         # live fullscreen TUI

`FEATHERAGENT_PREFIX` overrides the install prefix (default `~/.local`).
EOF

# Tarball + checksum.
dist_name="featheragent-arch-x86_64"
# Distribution must not carry the developer host virtual environment.
rm -rf "$out/share/ddgs/.venv"
tar -C "$here/dist" -czf "$here/dist/$dist_name.tar.gz" featheragent
(cd "$here/dist" && sha256sum "$dist_name.tar.gz" >"$dist_name.tar.gz.sha256")

echo "distribution: $out"
du -sh "$out" "$here/dist/$dist_name.tar.gz" | sed 's/^/  /'
