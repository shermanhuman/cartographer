#!/bin/bash
# Run the real scripts, with both clients, the viewer and hc confined to a fixture.
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export HOME=$work PATH="$work:$PATH" SUGARHOUSE_VERSION=v1.2.3
cat > "$work/stub" <<'STUB'
#!/bin/bash
set -eu
echo "${host:-linux} ${0##*/} $1" >> "$HOME/log"
case ${0##*/} in
  hc) if [[ -f $HOME/offline ]]; then echo unavailable >&2; exit 1; fi
      shift 6
      host=mac "$@" ;;
  mise) case $1 in
          use) [[ $3 == github:shermanhuman/cartographer@1.2.3 ]] ;;
          exec) echo "cartographer ${cli:-1.2.3}" ;;
        esac ;;
  claude) [[ $2 == list ]]; echo '[]' ;;
  codex) if [[ ${host:-} == mac && $2 != list ]]; then exit 1; fi
         if [[ $2 == list ]]; then
           if [[ ${host:-} == mac ]]; then echo '{"installed":[]}'
           else printf '{"installed":[{"pluginId":"cartographer@cartographer","version":"%s"}]}\n' "$(cat "$HOME/plugin")"
           fi
         elif [[ $2 == add ]]; then echo 1.2.3 > "$HOME/plugin"; fi ;;
  curl) printf '{"version":"%s"}\n' "$(cat "$HOME/viewer")" ;;
  systemctl) [[ $* == '--user restart cartographer-serve' ]]
             echo 1.2.3 > "$HOME/viewer" ;;
esac
STUB
chmod +x "$work/stub"
for tool in hc mise claude codex curl systemctl; do ln -s stub "$work/$tool"; done
echo 1.2.2 > "$work/plugin"
echo 1.2.2 > "$work/viewer"
touch "$work/offline"
code=0
./deploy.sh || code=$?
[[ $code == 75 && $(wc -l < "$work/log") -eq 1 ]]
rm "$work/offline"
if ./health.sh --once; then exit 1; fi
./deploy.sh
./health.sh
./deploy.sh
[[ $(grep -c 'mac mise use' "$work/log") == 2 ]]
[[ $(grep -c 'linux systemctl' "$work/log") == 1 ]]
[[ $(cat "$work/plugin") == 1.2.3 ]]
if cli=1.2.2 ./deploy.sh; then exit 1; fi
