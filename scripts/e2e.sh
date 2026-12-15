#!/usr/bin/env bash
# Run the e2e flows against the sample app on droidsim or an emulator.
# Usage: scripts/e2e.sh --target droidsim|emulator [--port N] [--device SERIAL]
# Env: E2E_NO_TARGET_FLAG=1 omits --android-target; E2E_DRIVER=<name> passes --driver;
# reports and screenshots land in e2e/out/ (gitignored); JAVA_HOME/ANDROID_HOME are
# defaulted for the Gradle build. Bash 3 compatible.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TARGET=""
PORT=5592
DEVICE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --target) TARGET="$2"; shift 2 ;;
    --port) PORT="$2"; shift 2 ;;
    --device) DEVICE="$2"; shift 2 ;;
    -h|--help) sed -n 2,7p "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
case "$TARGET" in
  droidsim|emulator) ;;
  *) echo "--target droidsim|emulator is required" >&2; exit 2 ;;
esac

export ADB_MDNS=0 ADB_MDNS_OPENSCREEN=0
APP_DIR="$ROOT/testapps/android"
APK="$APP_DIR/app/build/outputs/apk/debug/app-debug.apk"

# Always build: Gradle is incremental, so an up-to-date APK costs seconds and a
# stale one never ships.
[ -n "${JAVA_HOME:-}" ] || JAVA_HOME="$(/usr/libexec/java_home -v 21)"
export JAVA_HOME
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
(cd "$APP_DIR" && ./gradlew -q :app:assembleDebug)

(cd "$ROOT" && go build -o ./maestro-runner .)

STARTED=0
cleanup() {
  if [ "$STARTED" = 1 ]; then
    droidsim stop --port "$PORT" || true
  fi
}
trap cleanup EXIT

# Without the optional `droidsim` wrapper on PATH, maestro-runner itself starts
# and stops the instance (--start-droidsim) and installs the APK (--app-file).
SELF_START=0
if [ "$TARGET" = droidsim ]; then
  if [ -z "$DEVICE" ]; then
    if command -v droidsim >/dev/null 2>&1; then
      DEVICE="127.0.0.1:$PORT"
      droidsim start --port "$PORT"
      STARTED=1
    else
      SELF_START=1
      export MAESTRO_DROIDSIM_PORTS="$PORT-$PORT"
    fi
  fi
else
  if [ -z "$DEVICE" ]; then
    DEVICE="$(adb devices | awk '/^emulator-[0-9]+[ \t]+device/ {print $1; exit}')"
    [ -n "$DEVICE" ] || { echo "no running emulator found; pass --device" >&2; exit 2; }
  fi
fi

if [ "$SELF_START" = 0 ]; then
  adb -s "$DEVICE" install -r "$APK"
fi

# Arguments as one array so paths with spaces survive (Bash 3: expand with
# ${ARGS[@]+"${ARGS[@]}"} under set -u).
ARGS=()
if [ "$SELF_START" = 1 ]; then
  ARGS+=(--start-droidsim --app-file "$APK")
else
  ARGS+=(--device "$DEVICE")
fi
if [ "${E2E_NO_TARGET_FLAG:-0}" != 1 ]; then
  ARGS+=(--android-target "$TARGET")
fi
# Reports and screenshots go under the gitignored e2e/out/ (E2E_DRIVER: e.g.
# uiautomator2 to run the emulator with another driver).
if [ -n "${E2E_DRIVER:-}" ]; then
  ARGS+=(--driver "$E2E_DRIVER")
fi
"$ROOT/maestro-runner" ${ARGS[@]+"${ARGS[@]}"} test --output "$ROOT/e2e/out/reports" "$ROOT/e2e/flows/"
