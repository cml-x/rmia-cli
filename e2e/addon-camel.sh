#!/usr/bin/env bash
# Runs the addon camel end to end on this machine: rmia addon, then the commands of Camel through
# rmia. It installs the Camel CLI with its official script if needed, and needs Java 21 or later.
# The context of rmia is a folder of its own (RMIA_HOME), so the one of the user is left alone.
# Usage: ./addon-camel.sh [rmia binary]   (default the rmia on the PATH)
# Writes results/<date>_<time>-addon-camel/ (log and summary.md).
set -uo pipefail
cd "$(dirname "$0")"

RMIA=${1:-rmia}
RUN=results/$(date +%Y-%m-%d_%H%M%S)-addon-camel
mkdir -p "$RUN"
LOG=$RUN/addon-camel.log
WORK=$(mktemp -d)
export RMIA_HOME=$WORK/home CAMEL_SELF_UPDATE_CHECK=false
mkdir -p "$RMIA_HOME" "$WORK/routes"
trap 'rm -rf "$WORK"' EXIT
FAILED=0
PASSED=0

r() { echo "\$ rmia $*" >>"$LOG"; (cd "$WORK/routes" && "$RMIA" "$@") >>"$LOG" 2>&1; }
check() {
  local what=$1; shift
  if eval "$*" >>"$LOG" 2>&1; then
    echo "  ok      $what" | tee -a "$LOG"; PASSED=$((PASSED + 1))
  else
    echo "  FAILED  $what" | tee -a "$LOG"; FAILED=$((FAILED + 1))
  fi
}
last() { tail -n "${1:-20}" "$LOG"; }

echo "== addon camel with $("$RMIA" version), Java: $(java -version 2>&1 | head -1)" | tee "$LOG"

echo "-- without the addon"
check "addon list shows camel disabled" "r addon list && last 2 | grep -q 'camel  *disabled'"
check "rmia init is refused and says how to enable the addon" "! r init hello.yaml && last 1 | grep -q 'rmia addon enable camel'"
check "nothing was written" "[ ! -e $WORK/routes/hello.yaml ]"
check "rmia version is the one of rmia" "r version && ! last 1 | grep -qi camel"

echo "-- enable"
check "addon enable camel installs Camel 4.22" "r addon enable camel && last 5 | grep -q 'camel is enabled'"
check "the addon is in addons/addons.json, apart from config.json" \
  "grep -q camel $RMIA_HOME/addons/addons.json && ! grep -qs camel $RMIA_HOME/config.json"
check "addon list shows the program" "r addon list && last 2 | grep -q 'camel  *enabled'"
check "a second enable keeps it" "r addon enable camel && last 5 | grep -q 'camel is enabled'"

echo "-- rmia init, the only command of Camel through rmia"
check "rmia version is still the one of rmia" "r version && ! last 1 | grep -qi camel"
check "rmia init writes a route" "r init hello.yaml && grep -q 'route' $WORK/routes/hello.yaml"
check "rmia init of an unknown kind of file ends with the status of Camel" "! r init hello.unknown"
check "rmia run is no command of rmia" "! r run hello.yaml && last 3 | grep -q 'unknown command'"
check "rmia camel is no command of rmia" "! r camel version && last 3 | grep -q 'unknown command'"
CAMEL=$(sed -n 's/.*"program": *"\(.*\)".*/\1/p' "$RMIA_HOME/addons/addons.json" | sed 's/\\\\/\//g')
check "Camel itself runs the route" "(cd $WORK/routes && '$CAMEL' run hello.yaml --max-seconds=10) 2>&1 | grep -q 'Hello Camel'"

echo "-- disable"
check "addon disable keeps the tool and says how to remove it" "r addon disable camel && last 3 | grep -q 'stays installed'"
check "rmia init is refused again" "! r init other.yaml && last 1 | grep -q 'rmia addon enable camel'"

{
  echo "# rmia addon camel"
  echo
  echo "Run of $(date '+%Y-%m-%d %H:%M'), \`$("$RMIA" version)\`: $PASSED passed, $FAILED failed. Log: [addon-camel.log](addon-camel.log)."
} >"$RUN/summary.md"
echo "== $PASSED passed, $FAILED failed, results in e2e/$RUN"
[ $FAILED -eq 0 ]
