#!/usr/bin/env bash
# Showcase benchmark (docs/benchmark-showcase.md): three setups on the sample app.
#   A  Maestro CLI on an emulator         B  maestro-runner on the emulator
#   C  maestro-runner on droidsim (default settings, --settle-mode auto)
# Scenarios (each run N times, setups interleaved A,B,C per round; medians in the summary):
#   s1  cold CI job: no device -> start device -> install APK -> strong-flow suite -> stop device
#   s2  strong-flow suite on a running device (APK reinstalled before each run, untimed)
#   s3  login-gated suite (e2e/bench/login): A and B log in through the UI in every flow; C saves an
#       app-state snapshot once (counted) and restores it per flow. Also times C on the UI login ("Cui").
#   s4  parallel on a laptop: the strong suite twice (14 flows); C on 4 droidsims (--parallel 4), A and B on one
#       emulator (four emulators do not fit next to normal work on a 32 GB Mac)
#
# Usage: scripts/bench-showcase.sh [--scenarios s1,s2,s3,s4] [--setups A,B,C] [--runs 3] [--out DIR]
#          [--avd pixel] [--emu-port 5570] [--ds-port 5590] [--ds-ports 5590,5592,5594,5596]
#          [--maestro PATH] [--no-warmup] [--no-build]
# Needs: the machine-local `droidsim` wrapper on PATH, the Android emulator, Maestro CLI (default
# ~/.maestro/bin/maestro) on JDK 21, python3. Output: DIR (default e2e/out/bench-showcase/<time>) with
# runs.tsv, s1-phases.tsv, memory.tsv, per-run logs and reports, and summary.json/summary.md from
# scripts/bench-showcase.py. The emulator is booted cold (-no-snapshot-load -no-snapshot-save) by this script
# and killed at the end; droidsims it starts are stopped at the end. Bash 3 compatible.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCENARIOS="s1,s2,s3,s4"
SETUPS="A,B,C"
RUNS=3
OUT=""
AVD=pixel
EMU_PORT=5570
DS_PORT=5590
DS_PORTS="5590,5592,5594,5596"
MAESTRO="$HOME/.maestro/bin/maestro"
WARMUP=1
BUILD=1
while [ $# -gt 0 ]; do
  case "$1" in
    --scenarios) SCENARIOS="$2"; shift 2 ;;
    --setups) SETUPS="$2"; shift 2 ;;
    --runs) RUNS="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --avd) AVD="$2"; shift 2 ;;
    --emu-port) EMU_PORT="$2"; shift 2 ;;
    --ds-port) DS_PORT="$2"; shift 2 ;;
    --ds-ports) DS_PORTS="$2"; shift 2 ;;
    --maestro) MAESTRO="$2"; shift 2 ;;
    --no-warmup) WARMUP=0; shift ;;
    --no-build) BUILD=0; shift ;;
    -h|--help) sed -n 2,21p "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

has() { case ",$1," in *",$2,"*) return 0 ;; *) return 1 ;; esac; }

export ADB_MDNS=0 ADB_MDNS_OPENSCREEN=0
export MAESTRO_CLI_NO_ANALYTICS=1 MAESTRO_CLI_ANALYSIS_NOTIFICATION_DISABLED=true MAESTRO_RUNNER_NO_TELEMETRY=1
[ -n "${JAVA_HOME:-}" ] || JAVA_HOME="$(/usr/libexec/java_home -v 21)"
export JAVA_HOME
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
SDK_ROOT="${ANDROID_SDK_ROOT:-/opt/homebrew/share/android-commandlinetools}"
EMULATOR="$SDK_ROOT/emulator/emulator"
EMU="emulator-$EMU_PORT"
DS="127.0.0.1:$DS_PORT"
RUNNER="$ROOT/maestro-runner"
APK="$ROOT/testapps/android/app/build/outputs/apk/debug/app-debug.apk"
[ -n "$OUT" ] || OUT="$ROOT/e2e/out/bench-showcase/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$OUT/logs" "$OUT/reports" "$OUT/flows"
echo "output: $OUT"

command -v droidsim >/dev/null 2>&1 || { echo "the droidsim wrapper is not on PATH" >&2; exit 2; }
[ -x "$EMULATOR" ] || { echo "no emulator at $EMULATOR" >&2; exit 2; }
if has "$SETUPS" A; then [ -x "$MAESTRO" ] || { echo "no Maestro CLI at $MAESTRO" >&2; exit 2; }; fi

if [ "$BUILD" = 1 ]; then
  (cd "$ROOT/testapps/android" && unset ANDROID_SDK_ROOT && ./gradlew -q :app:assembleDebug) || exit 1
  (cd "$ROOT" && go build -o ./maestro-runner .) || exit 1
fi
[ -f "$APK" ] || { echo "no APK at $APK" >&2; exit 2; }

# Refuse to share devices with another session.
if adb devices | grep -q "^$EMU[[:space:]]"; then echo "$EMU is already running; pick another --emu-port" >&2; exit 2; fi
if pgrep -f "avd $AVD( |$)" >/dev/null 2>&1; then echo "AVD $AVD is already in use" >&2; exit 2; fi
for p in $(echo "$DS_PORT,$DS_PORTS" | tr , ' ' | sort -u); do
  if droidsim status --port "$p" 2>/dev/null | grep -qv "not running"; then
    echo "droidsim port $p is already in use; pick other ports" >&2; exit 2
  fi
done

# Flow sets. The strong suite is copied from e2e/flows; s4 runs it twice under distinct names.
STRONG="02_basics_counter 03_form_input 05_dialog 06_legacy_view 07_back_stack 09_javascript 10_repeat_retry"
mkdir -p "$OUT/flows/strong" "$OUT/flows/strong_x2"
for f in $STRONG; do
  cp "$ROOT/e2e/flows/$f.yaml" "$OUT/flows/strong/"
  for k in a b; do
    sed "s/^name: /name: $k - /" "$ROOT/e2e/flows/$f.yaml" \
      > "$OUT/flows/strong_x2/${k}_$f.yaml"
  done
done
LOGIN="$ROOT/e2e/bench/login"

now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
sub() { echo "$1 - $2" | bc; }

RUNS_TSV="$OUT/runs.tsv"
PHASES_TSV="$OUT/s1-phases.tsv"
MEM_TSV="$OUT/memory.tsv"
[ -f "$RUNS_TSV" ] || printf 'scenario\tsetup\trun\trc\twall_s\trunner_peak_rss_kb\treport\n' > "$RUNS_TSV"
[ -f "$PHASES_TSV" ] || printf 'setup\trun\tboot_s\tinstall_s\tsuite_s\tstop_s\ttotal_s\n' > "$PHASES_TSV"
[ -f "$MEM_TSV" ] || printf 'label\tcomponent\tpids\trss_kb\tfootprint_kb\n' > "$MEM_TSV"

EMU_PID=""
DS_STARTED=""
cleanup() {
  for p in $DS_STARTED; do droidsim stop --port "$p" >/dev/null 2>&1 || true; done
  DS_STARTED=""
  if [ -n "$EMU_PID" ]; then
    adb -s "$EMU" emu kill >/dev/null 2>&1 || true
    wait "$EMU_PID" 2>/dev/null || true
    EMU_PID=""
  fi
}
trap cleanup EXIT

emu_boot() { # cold boot, until sys.boot_completed=1
  ANDROID_HOME="$SDK_ROOT" ANDROID_SDK_ROOT="$SDK_ROOT" "$EMULATOR" -avd "$AVD" -port "$EMU_PORT" -no-window -no-audio -no-boot-anim \
    -no-snapshot-load -no-snapshot-save >>"$OUT/logs/emulator.log" 2>&1 &
  EMU_PID=$!
  local deadline=$(( $(date +%s) + 180 ))
  until [ "$(adb -s "$EMU" shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ]; do
    if [ "$(date +%s)" -gt "$deadline" ] || ! kill -0 "$EMU_PID" 2>/dev/null; then
      echo "emulator did not boot" >&2; return 1
    fi
    sleep 0.25
  done
}
emu_stop() { # until the emulator process has exited
  adb -s "$EMU" emu kill >/dev/null 2>&1 || true
  wait "$EMU_PID" 2>/dev/null || true
  EMU_PID=""
}
ds_start() { droidsim start --port "$1" >>"$OUT/logs/droidsim.log" 2>&1 && DS_STARTED="$DS_STARTED $1"; }
ds_stop() {
  droidsim stop --port "$1" >>"$OUT/logs/droidsim.log" 2>&1
  local rest="" p
  for p in $DS_STARTED; do [ "$p" = "$1" ] || rest="$rest $p"; done
  DS_STARTED="$rest"
}
install_apk() { adb -s "$1" install -r "$APK" >/dev/null 2>&1; }

# suite_cmd SETUP DEVICE REPORT_DIR PATH... : sets CMD to one test command (A writes junit, B/C report.json)
suite_cmd() {
  local setup=$1 dev=$2 rep=$3; shift 3
  mkdir -p "$rep"
  case "$setup" in
    A) CMD=("$MAESTRO" --device "$dev" test --format junit --output "$rep/report.xml" "$@") ;;
    B) CMD=("$RUNNER" --device "$dev" --android-target emulator test --output "$rep" --flatten "$@") ;;
    C|Cui) CMD=("$RUNNER" --device "$dev" --android-target droidsim test --output "$rep" --flatten "$@") ;;
  esac
}
suite() { suite_cmd "$@"; "${CMD[@]}"; }

record() { # scenario setup run rc wall rss report
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$@" >> "$RUNS_TSV"
  echo "  $1 $2 run$3 rc=$4 wall=${5}s"
}

fp_kb() { # macOS footprint of one pid, in KB
  footprint "$1" 2>/dev/null | awk '/Footprint:/ {for (i = 1; i < NF; i++) if ($i == "Footprint:") {
    v = $(i + 1); u = $(i + 2); if (u == "GB") v *= 1048576; else if (u == "MB") v *= 1024; printf "%d", v; exit}}
    END {if (!v) print 0}'
}
mem_snapshot() { # label: RSS and footprint of the emulator and each running droidsim we started
  local label=$1 pids rss fp p
  if [ -n "$EMU_PID" ]; then
    pids=$(pgrep -f "qemu-system.*-avd $AVD" | tr '\n' ' ')
    [ -n "$pids" ] || pids=$(pgrep -P "$EMU_PID" | tr '\n' ' ')
    rss=0; fp=0
    for p in $pids; do
      rss=$(( rss + $(ps -o rss= -p "$p" | tr -d ' ') ))
      fp=$(( fp + $(fp_kb "$p") ))
    done
    printf '%s\temulator\t%s\t%s\t%s\n' "$label" "$pids" "$rss" "$fp" >> "$MEM_TSV"
  fi
  for d in $DS_STARTED; do
    pids=$(pgrep -f "droidsim-$d( |/|$)" | tr '\n' ' ')
    rss=0; fp=0
    for p in $pids; do
      rss=$(( rss + $(ps -o rss= -p "$p" | tr -d ' ') ))
      fp=$(( fp + $(fp_kb "$p") ))
    done
    printf '%s\tdroidsim-%s\t%s\t%s\t%s\n' "$label" "$d" "$pids" "$rss" "$fp" >> "$MEM_TSV"
  done
}

# run_one SCENARIO SETUP RUN DEVICE PATH... : reinstall (untimed), then time one suite command
run_one() {
  local sc=$1 setup=$2 i=$3 dev=$4; shift 4
  local rep="$OUT/reports/$sc-$setup-$i" log="$OUT/logs/$sc-$setup-$i.log"
  install_apk "$dev"
  local s e rc
  s=$(now)
  suite_cmd "$setup" "$dev" "$rep" "$@"
  /usr/bin/time -l "${CMD[@]}" > "$log" 2>&1
  rc=$?
  e=$(now)
  record "$sc" "$setup" "$i" "$rc" "$(sub "$e" "$s")" "$(awk '/maximum resident set size/ {print int($1/1024)}' "$log")" "$rep"
}

# ---- warm-up: one untimed strong-suite run per setup (driver installs, JVM and Gradle caches)
if [ "$WARMUP" = 1 ]; then
  echo "warm-up"
  if has "$SETUPS" A || has "$SETUPS" B; then
    emu_boot || exit 1
    install_apk "$EMU"
    has "$SETUPS" A && suite A "$EMU" "$OUT/reports/warmup-A" "$OUT/flows/strong" > "$OUT/logs/warmup-A.log" 2>&1
    has "$SETUPS" B && suite B "$EMU" "$OUT/reports/warmup-B" "$OUT/flows/strong" > "$OUT/logs/warmup-B.log" 2>&1
    emu_stop
  fi
  if has "$SETUPS" C; then
    ds_start "$DS_PORT" || exit 1
    install_apk "$DS"
    suite C "$DS" "$OUT/reports/warmup-C" "$OUT/flows/strong" > "$OUT/logs/warmup-C.log" 2>&1
    ds_stop "$DS_PORT"
  fi
fi

# ---- s1: cold CI job (no device running at the start of each run)
if has "$SCENARIOS" s1; then
  echo "s1 cold CI job"
  i=1
  while [ "$i" -le "$RUNS" ]; do
    for setup in A B C; do
      has "$SETUPS" "$setup" || continue
      rep="$OUT/reports/s1-$setup-$i"; log="$OUT/logs/s1-$setup-$i.log"
      t0=$(now)
      if [ "$setup" = C ]; then ds_start "$DS_PORT"; dev=$DS; else emu_boot; dev=$EMU; fi
      t1=$(now)
      install_apk "$dev"
      t2=$(now)
      suite "$setup" "$dev" "$rep" "$OUT/flows/strong" > "$log" 2>&1
      rc=$?
      t3=$(now)
      mem_snapshot "s1-$setup-$i"
      t3m=$(now)
      if [ "$setup" = C ]; then ds_stop "$DS_PORT"; else emu_stop; fi
      t4=$(now)
      # The memory snapshot is not part of the job: take its time out.
      total=$(sub "$(sub "$t4" "$t0")" "$(sub "$t3m" "$t3")")
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$setup" "$i" "$(sub "$t1" "$t0")" "$(sub "$t2" "$t1")" \
        "$(sub "$t3" "$t2")" "$(sub "$t4" "$t3m")" "$total" >> "$PHASES_TSV"
      record s1 "$setup" "$i" "$rc" "$total" "" "$rep"
    done
    i=$((i + 1))
  done
fi

# ---- s2-s4 need running devices
NEED_EMU=0; NEED_DS=0
for sc in s2 s3 s4; do
  if has "$SCENARIOS" "$sc"; then
    { has "$SETUPS" A || has "$SETUPS" B; } && NEED_EMU=1
    has "$SETUPS" C && NEED_DS=1
  fi
done
[ "$NEED_EMU" = 1 ] && { emu_boot || exit 1; }
[ "$NEED_DS" = 1 ] && { ds_start "$DS_PORT" || exit 1; }

if has "$SCENARIOS" s2; then
  echo "s2 strong-flow suite"
  i=1
  while [ "$i" -le "$RUNS" ]; do
    for setup in A B C; do
      has "$SETUPS" "$setup" || continue
      dev=$EMU; [ "$setup" = C ] && dev=$DS
      run_one s2 "$setup" "$i" "$dev" "$OUT/flows/strong"
    done
    i=$((i + 1))
  done
fi

if has "$SCENARIOS" s3; then
  echo "s3 login-gated suite"
  i=1
  while [ "$i" -le "$RUNS" ]; do
    for setup in A B C Cui; do
      case "$setup" in Cui) has "$SETUPS" C || continue ;; *) has "$SETUPS" "$setup" || continue ;; esac
      case "$setup" in
        A|B) run_one s3 "$setup" "$i" "$EMU" "$LOGIN/ui" ;;
        Cui) run_one s3 Cui "$i" "$DS" "$LOGIN/ui" ;;
        C)
          # The one-time save counts: wall clock around both commands.
          install_apk "$DS"
          rep="$OUT/reports/s3-C-$i"; log="$OUT/logs/s3-C-$i.log"
          s=$(now)
          suite C "$DS" "$rep/save" "$LOGIN/setup/save_login.yaml" > "$log.save" 2>&1
          rc1=$?
          suite C "$DS" "$rep" "$LOGIN/restore" > "$log" 2>&1
          rc=$?
          e=$(now)
          [ "$rc1" = 0 ] || rc=$rc1
          record s3 C "$i" "$rc" "$(sub "$e" "$s")" "" "$rep"
          ;;
      esac
    done
    i=$((i + 1))
  done
fi

if has "$SCENARIOS" s4; then
  echo "s4 parallel on a laptop"
  DEVS=""
  if has "$SETUPS" C; then
    for p in $(echo "$DS_PORTS" | tr , ' '); do
      case " $DS_STARTED " in *" $p "*) ;; *) ds_start "$p" || exit 1 ;; esac
      DEVS="$DEVS,127.0.0.1:$p"
    done
    DEVS="${DEVS#,}"
  fi
  NPAR=$(echo "$DS_PORTS" | tr , '\n' | wc -l | tr -d ' ')
  i=1
  while [ "$i" -le "$RUNS" ]; do
    for setup in A B C; do
      has "$SETUPS" "$setup" || continue
      rep="$OUT/reports/s4-$setup-$i"; log="$OUT/logs/s4-$setup-$i.log"
      if [ "$setup" = C ]; then
        for d in $(echo "$DEVS" | tr , ' '); do install_apk "$d"; done
        s=$(now)
        /usr/bin/time -l "$RUNNER" --device "$DEVS" --android-target droidsim test --parallel "$NPAR" \
          --output "$rep" --flatten "$OUT/flows/strong_x2" > "$log" 2>&1
        rc=$?
        e=$(now)
        record s4 C "$i" "$rc" "$(sub "$e" "$s")" "$(awk '/maximum resident set size/ {print int($1/1024)}' "$log")" "$rep"
      else
        run_one s4 "$setup" "$i" "$EMU" "$OUT/flows/strong_x2"
      fi
    done
    i=$((i + 1))
  done
fi

mem_snapshot "end"
cleanup
python3 "$ROOT/scripts/bench-showcase.py" "$OUT"
