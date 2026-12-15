# EXPERIMENTAL: app-state snapshots (droidsim only)

Two fork-only flow commands save an app's data on droidsim and put it back later, so a flow can skip slow setup
such as logging in. They are not part of Maestro's schema, and a flow that uses them only runs on this fork with
droidsim. The feature is experimental and may be removed.

```yaml
# Do the setup once, then save it.
- launchApp:
    clearState: true
# ... log in through the UI ...
- saveAppState: logged_in

# Later flows: start from the saved state.
- restoreAppState: logged_in
- launchApp            # without clearState
- assertVisible: "Logged in as alice"
```

Long form (both commands): `{name: logged_in, appId: com.example.app}`. `appId` defaults to the flow's `appId`.
`label`, `optional` and `platform` work as on other steps. `${VAR}` works in `name` and `appId`.

## What it does

droidsim keeps an app's data as plain host folders under `~/.apksim/run/<instance>/`:

- `data/data/<pkg>` (credential-encrypted storage: SharedPreferences, databases, files)
- `data/user_de/0/<pkg>` (device-encrypted storage)
- `sdcard/Android/data/<pkg>` (app-specific external storage)

`saveAppState: <name>` stops the app through the control socket (`am force-stop`), copies those folders, and leaves
the app stopped. `restoreAppState: <name>` stops the app, replaces the folders with the copy, and does not start it:
the next `launchApp` (without `clearState`) does.

On macOS the copy is an APFS copy-on-write clone (`clonefile`), so it takes milliseconds and almost no disk.
On Linux, or across volumes, it falls back to a plain recursive copy.

Snapshots live in `~/.cache/maestro-runner/app-state/<pkg>/<name>/`. Change the root with `--app-state-dir DIR` or
`MAESTRO_APP_STATE_DIR`. Saving the same name again replaces the snapshot; the old one is kept until the new one is in
place. An flock on `<root>/<pkg>/.lock` keeps two runners from saving or restoring one app's snapshots at once; a
runner gives up with an error after waiting 2 minutes for it. Each
snapshot has a `manifest.json` with the APK's identity (every APK file `pm path` lists, so `base.apk` and any splits:
total size, newest mtime, SHA-256), the droidsim (apksim pack) version and the time it was created.

## Guards

- Restoring into a different build of the app fails with a clear message (the SHA-256 or size of the APK files
  differs, a split included). Save the state again with the new build. Reinstalling the same build is fine.
- A restore that fails is all or nothing: it clones every folder into a staging folder next to its target first,
  then swaps the targets, moving the old folders aside. If any step returns an error, the old folders are put back
  and the stages removed, so the app's data stays as it was.
- A restore that is killed mid-swap can leave some folders restored, some old and one moved aside. The next
  `saveAppState` or `restoreAppState` of that app on the same instance puts a moved-aside folder back first (a
  `launchApp` in between starts without it). Other leftovers are removed once a later restore has staged every
  folder. A snapshot that a killed save had moved aside is put back the same way.
- The manifest is checked before anything changes: its app id and name must match, and its folder list must be
  exactly the app's three data folders. A snapshot folder that is a symlink is refused.
- Bad names (anything but letters, digits, `.`, `_` and `-`) fail before the app is stopped.
- A different droidsim version only logs a warning.
- On any other target (emulator, phone, iOS, web), both commands fail with
  "saveAppState/restoreAppState are experimental and droidsim-only".

## Limits

- Only the three folders above are saved. Runtime permissions, accounts, the keystore, other apps' data and
  anything outside the app's folders are not.
- Snapshots are per app and per machine; they are not portable between hosts or droidsim versions.
- A flow that restores state depends on the flow that saved it. Make it order-safe: the sample flow
  `e2e/flows/16_appstate_restore.yaml` first tries an `optional` restore, and runs the save flow (15) through
  `runFlow` when the app comes up logged out. Then it clears the app's data and checks that a required restore
  logs it in again.
- `maestro` itself does not know these commands; keep such flows in a droidsim-only suite or tag them
  `droidsim-only`.

## Measured (sample app, droidsim, Apple silicon)

From the e2e flows 15 and 16 (`scripts/e2e.sh --target droidsim`). "Log in
through the UI" is flow 15 from `launchApp` with `clearState` to the welcome text; the sample app's sign-in includes
a simulated 1 s server call, as a real login would make one.

Median of 5 runs (droidsim 1.1.17205650, flows 15 and 16 run back to back, all 10 passed). Measured 2026-12-15, before
the [faster launch waits](droidsim.md#launch-timing), so both paths' launches are slower here than now:

| Path | Median | Runs (s) |
|------|--------|----------|
| Log in through the UI: `launchApp` (clearState) + 7 login steps | **3.32 s** | 3.27, 3.32, 3.32, 3.47, 3.33 |
| of that, `launchApp` with clearState | 1.66 s | 1.62, 1.67, 1.64, 1.79, 1.66 |
| of that, the login steps (1.0 s of it is the simulated sign-in) | 1.67 s | 1.65, 1.64, 1.68, 1.67, 1.68 |
| `restoreAppState` + `launchApp` | **1.65 s** | 1.62, 1.65, 1.66, 1.67, 1.64 |
| of that, `restoreAppState` (APFS clone) | 0.010 s | 0.010, 0.010, 0.023, 0.011, 0.010 |
| `saveAppState` (stop + clone) | 0.042 s | 0.042, 0.041, 0.049, 0.042, 0.043 |

Re-measured on 2026-12-15 with the faster launch (median of 5 runs): logging in through the UI 2.43 s (`launchApp`
with clearState 0.75 s, login steps 1.67 s), `restoreAppState` + `launchApp` **0.75 s** (restore 55 ms), `saveAppState`
72 ms. The restored path is now 3.2x faster to the logged-in screen.

Restoring costs well under 0.1 s, so a restored flow pays only for the launch: it saves the whole login (1.67 s here;
2x faster to the logged-in screen in the table, 3.2x with the faster launch). An app whose login spans several screens or a real network call saves more.

Flow 16 as a whole takes much longer than a restore: it first makes sure the snapshot exists (a `when: visible:`
condition), then clears the app's data to prove the restore. A suite that always runs the save flow first needs
neither.

## How to remove it

The feature came in one merge commit (`experimental/app-state`). Revert that merge (`git revert -m 1 <merge sha>`),
or delete by hand:

- `pkg/appstate/`, `pkg/flow/appstate*.go`, `pkg/executor/appstate*.go`, `pkg/driver/droidsim/appstate*.go`,
  `pkg/cli/appstate.go`, this file, `e2e/flows/15_appstate_save.yaml`, `e2e/flows/16_appstate_restore.yaml`.
- One-line hooks: `parseAppStateStep` in `pkg/flow/parser.go`, `runAppStateStep` in `runStep` and `runNestedStep`
  (`pkg/executor/flow_runner.go`), and `dsdriver.WithAppState(...)` in `pkg/cli/android_droidsim.go` (back to
  `driver, _ := dsdriver.New(...)`).
- The sample app's `LoginActivity.kt`, its manifest entry and the `LoginNavButton()` line in `MainActivity.kt`
  (optional: they are harmless).
