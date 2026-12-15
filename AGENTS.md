# maestro-runner-droidsim

Private fork of [devicelab-dev/maestro-runner](https://github.com/devicelab-dev/maestro-runner) (Go, runs Maestro YAML
flows) that adds **droidsim** (apksim, `android apksim` in the Android CLI) as an Android target next to emulators,
real devices, iOS and web. Upstream is the `upstream` git remote; keep changes additive so upstream merges stay easy.

## Layout
- `main.go`, `pkg/cli/` — CLI, device + driver selection (`pkg/cli/android.go`, `pkg/cli/test.go`).
- `pkg/core/driver.go` — `core.Driver` interface every driver implements.
- `pkg/driver/{devicelab,uiautomator2,appium,wda,devicelab_ios,devicelab_ios_legacy,browser,mock}` — drivers.
- `pkg/driver/droidsim/` — droidsim Android driver (reuses `pkg/driver/uiautomator2` via its `UIA2Client` interface).
- `pkg/droidsim/` — droidsim control-socket client, dump-views → UIAutomator XML, process start/stop.
- `pkg/appstate/` — EXPERIMENTAL droidsim app-state snapshots (`docs/experimental-app-state.md`).
- `pkg/device/` — adb wrapper, device info/detection. `pkg/executor/` — flow scheduling, parallel runs.
- `drivers/` — prebuilt on-device agents (devicelab agent APKs are closed-source: never modify them).
- `testapps/android/` — sample Android app used by e2e flows in `e2e/flows/`.
- `docs/droidsim.md` — droidsim usage, limits, emulator fallback.

## Commands
- Build: `go build -o maestro-runner .`
- Format (before every commit): `gofmt -s -w <changed files>`; check: `make fmt-check`.
- Fast tier (only the packages you touched): `go test ./pkg/droidsim/... ./pkg/driver/droidsim/...` etc.
- Full unit suite: `go test ./pkg/...` (~6 min; run in the background).
- Vet: `go vet ./pkg/<pkg>/...`.
- droidsim device (machine-local wrapper `droidsim`; without it use `maestro-runner --start-droidsim`): `droidsim start --port N` → adb serial `127.0.0.1:N`; `droidsim stop --port N`. Use your own even port 5584–5598.
  Always `export ADB_MDNS=0 ADB_MDNS_OPENSCREEN=0` and pass `-s <serial>` to adb.
- e2e: `scripts/e2e.sh --target droidsim|emulator` (runs `e2e/flows/` against the sample app).

## Conventions
- droidsim detection: `getprop ro.droidsim` == `1`. Never assume a serial prefix.
- droidsim adbd runs single commands only: no `;`, `&`, `&&`, `sh -c`. `adb shell input`, `screencap`, `uiautomator`,
  `monkey` and `am force-stop` are broken there; use the control socket (`pkg/droidsim`).
- Keep emulator/device/iOS behaviour unchanged unless a droidsim branch needs it; droidsim code is gated on detection.
- Tests: table tests with fakes; no unit test may need a live device. End-to-end coverage is `scripts/e2e.sh`.
