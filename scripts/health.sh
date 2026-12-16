#!/bin/bash
# Sugarhouse reads this loopback viewer on soulglow. It can lag the CLI after a pin change.
set -euo pipefail
version=${SUGARHOUSE_VERSION#v}
cd "$HOME"
export PATH="$PATH:$HOME/.local/bin:$HOME/.local/share/mise/shims:/usr/local/bin"
[[ $(mise exec -- cartographer version) == "cartographer $version" ]] ||
  { echo "Cartographer CLI does not match $version" >&2; exit 1; }

viewer() {
  curl -fsS --max-time 5 http://127.0.0.1:7880/api/status |
    python3 -c 'import json, sys; print(json.load(sys.stdin)["version"])'
}
for attempt in {1..10}; do
  if actual=$(viewer) && [[ "$actual" == "$version" ]]; then
    echo "Cartographer CLI and viewer at $version"
    exit 0
  fi
  if [[ ${1:-} == --once || $attempt == 10 ]]; then break; fi
  sleep 2
done
echo "Expected Cartographer viewer $version, got ${actual:-no answer}" >&2
exit 1
