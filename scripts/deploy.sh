#!/bin/bash
# Run by Sugarhouse on soulglow after release.yml publishes the tagged binaries.
set -euo pipefail
version=${SUGARHOUSE_VERSION#v}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
export PATH="$PATH:$HOME/.local/bin:$HOME/.local/share/mise/shims:/usr/local/bin:/opt/homebrew/bin"

# hc runs this same function on the Mac. Work outside any project pins.
install_client() {
  set -euo pipefail
  cd "$HOME"
  export PATH="$PATH:$HOME/.local/bin:$HOME/.local/share/mise/shims:/usr/local/bin:/opt/homebrew/bin"
  mise use -g "github:shermanhuman/cartographer@$1"
  [[ $(mise exec -- cartographer version) == "cartographer $1" ]] ||
    { echo "Cartographer CLI does not match $1" >&2; exit 1; }

  # Preserve each machine's choice of clients and installed plugins.
  plugin_version() {
    "$1" plugin list --json | python3 -c '
import json, sys
data = json.load(sys.stdin)
plugins = data["installed"] if isinstance(data, dict) else data
for p in plugins:
    if p.get("pluginId", p.get("id")) == "cartographer@cartographer":
        print(p["version"])
        break'
  }
  for client in claude codex; do
    command -v "$client" >/dev/null || continue
    installed=$(plugin_version "$client")
    [[ -n "$installed" && $installed != "$1" ]] || continue
    case $client in
      claude) claude plugin marketplace update cartographer
              claude plugin update cartographer@cartographer ;;
      codex)  codex plugin marketplace upgrade cartographer
              codex plugin add cartographer@cartographer ;;
    esac
    [[ $(plugin_version "$client") == "$1" ]] ||
      { echo "$client's Cartographer plugin does not match $1" >&2; exit 1; }
  done
}

# An offline Mac is retryable. Keep an installation failure visible.
err=$(mktemp)
trap 'rm -f "$err"' EXIT
if ! hc exec --on macmacmac --timeout 600 -- bash -c "$(declare -f install_client); install_client $version" 2>"$err"; then
  cat "$err" >&2
  if grep -Eq 'unreachable|unavailable' "$err"; then exit 75; fi
  exit 1
fi
health="$(dirname "$0")/health.sh"
(install_client "$version")
if ! "$health" --once; then
  systemctl --user restart cartographer-serve
fi
