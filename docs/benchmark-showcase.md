# Showcase benchmark: where droidsim pays off

Four everyday scenarios, chosen to show where this fork plus droidsim is strongest, measured against two baselines.
Every number below was measured on 2026-12-15 with `scripts/bench-showcase.sh`. Raw results for charts:
[`media/bench-showcase.json`](media/bench-showcase.json).

| Setup | What |
|---|---|
| **A** | Maestro CLI 2.14.0 (JDK 21) on an Android emulator |
| **B** | maestro-runner (this fork, default devicelab driver) on the same emulator |
| **C** | maestro-runner on droidsim, default settings (`--settle-mode auto`) |

## Results (median wall seconds, lower is better)

| Scenario | A | B | C | A ÷ C | B ÷ C |
|---|---|---|---|---|---|
| S1 Cold CI job: start device, install, 7 flows, stop | 118.0 | 58.5 | **11.9** | **9.9×** | 4.9× |
| S2 Strong-flow suite, 7 flows, device running | 96.3 | 43.0 | **10.8** | **8.9×** | 4.0× |
| S3 Login-gated suite, 5 flows that start logged in | 120.9 | 47.8 | **7.3** | **16.7×** | 6.6× |
| S4 Same 7 flows twice (14) on a laptop: C on 4 droidsims, A and B on 1 emulator | 190.1 | 85.7 | **8.2** | **23.1×** | 10.4× |

Host memory of the devices: one emulator **5.6 GB** RSS right after a cold boot and one suite. It grew to **14.1 GB** after
about 45 minutes of runs. One droidsim takes **0.43 to 0.47 GB**, and four take **1.83 GB** together. The test runner
itself peaks at **426 MB** for Maestro (JVM) and **35 to 37 MB** for maestro-runner.

## Method

- Machine: Apple M6, 32 GB RAM, macOS 27.2.1. Other sessions were active on the host.
- Emulator: AVD `pixel`, API 36 (google_apis arm64, 2 GB guest RAM, 4 cores), `emulator-5570`, headless, booted cold
  with `-no-snapshot-load -no-snapshot-save -no-boot-anim`. Its user data persists between boots, so the Maestro
  driver and the devicelab agent stay installed, as on a CI image with a warm AVD.
- droidsim: apksim 1.1.17205650 (API 37) via the machine-local `droidsim` wrapper, ports 5590 (and 5592, 5594, 5596
  for S4).
- maestro-runner built from `main` @ 925c8bd. App: `testapps/android` debug APK (`dev.maestrorunner.sample`).
- Each setup gets one untimed warm-up run of the S2 suite first. Then every scenario runs 3 rounds, with setups
  interleaved A, B, C in each round. Times are wall clock around the whole command (`perl Time::HiRes`). Before
  each S2 to S4 run the APK is reinstalled (`adb install -r`, not timed).
- Medians count only runs where every flow passed. A failed flow waits out its 17 s element timeout, which would make
  a setup look slower than it is. B had flaky runs (see below), so it got 3 extra B-only rounds of S2 to S4. B's
  medians come from those 6 runs per scenario. A and C passed every run.
- Reproduce: `scripts/bench-showcase.sh` (all of S1 to S4), or for example
  `scripts/bench-showcase.sh --scenarios s3 --setups C --runs 5`. Summarise with
  `scripts/bench-showcase.py <out-dir> [extra-dir...]`.

### Scenarios

- **S1 Cold CI job.** Each run starts with no device running and times everything: start the device, install the APK,
  run the S2 suite, stop the device.
  - Emulator: cold boot until `sys.boot_completed=1`, then `adb emu kill` until the process exits.
  - droidsim: `droidsim start` / `droidsim stop`.
  - The memory sample taken before the stop is excluded from the time.
- **S2 Strong-flow suite.** Seven flows from `e2e/flows`: 02 basics counter, 03 form input, 05 dialog, 06 legacy view,
  07 back stack, 09 JavaScript, 10 repeat/retry. The device is already running.
- **S3 Login-gated suite** (`e2e/bench/login/`). Five short flows that each need a logged-in user, then check or do one
  thing: profile, counter, dialog, form, log out. The sample app's sign-in includes a simulated 1 s server call.
  - A and B log in through the UI at the start of every flow with a shared `runFlow` subflow, the usual Maestro
    practice (`ui/`).
  - C runs the same flows with one line changed (`restore/`): `restoreAppState` from a snapshot. The setup flow that
    logs in and saves the snapshot runs once per suite run, and its time counts in C's time. The save flow takes 2.5 s of the 7.3 s, and the second command adds one more runner
    start-up.
  - `restoreAppState` is EXPERIMENTAL and droidsim-only; see [experimental-app-state.md](experimental-app-state.md).
  - Column **Cui** is C logging in through the UI like A and B: **13.2 s**. It splits C's gain into droidsim (9.2× over
    A) and the snapshot (1.8× more).
- **S4 Parallel on a laptop.** The S2 suite twice, 14 flows.
  - C: `--parallel 4` on four droidsims.
  - A and B: one emulator. Four emulators at 5.6 to 14 GB each do not fit next to normal work on a 32 GB Mac, so one
    emulator is what a laptop runs.

## Raw runs (wall seconds)

| Scenario | A | B | C |
|---|---|---|---|
| S1 | 116.9, 117.9, 118.0 | 58.5, 59.5, 58.5 | 12.1, 11.9, 11.9 |
| S2 | 100.1, 96.2, 96.3 | 38.4, 39.0, 54.1 ✗, 46.6, 43.0, 43.9 | 10.8, 10.8, 10.8 |
| S3 | 119.7, 121.1, 120.9 | 55.2 ✗, 46.3, 56.5 ✗, 58.9 ✗, 47.8, 49.1 | 7.3, 7.2, 7.2 (Cui: 13.2, 13.2, 13.3) |
| S4 | 189.9, 190.2, 190.1 | 75.0, 83.0 ✗, 87.2 ✗, 86.1, 85.7, 85.7 | 8.2, 8.2, 8.3 |

✗ = one flow failed in that run (excluded from the median). B's last three values per row are the extra B-only rounds.
They were run on a freshly booted emulator; B's S2 runs there were about 4 s slower than in the interleaved rounds. All
runs, flows passed and runner memory are in the JSON file.

### S1 phases (median seconds)

| Setup | Boot | Install | Suite | Stop |
|---|---|---|---|---|
| A | 13.1 | 1.4 | 101.6 | 1.0 |
| B | 13.4 | 1.3 | 43.0 | 1.4 |
| C | 0.57 | 0.24 | 10.8 | 0.34 |

### Per-flow seconds, S2 (median, passed flows only, from junit / report.json)

| Flow | A | B | C | A ÷ C |
|---|---|---|---|---|
| 02 basics counter + screenshot | 8.05 | 2.72 | 1.02 | 7.9× |
| 03 form input | 24.11 | 7.69 | 1.41 | 17.1× |
| 05 dialog | 13.24 | 4.57 | 1.03 | 12.9× |
| 06 legacy view | 12.46 | 4.69 | 1.37 | 9.1× |
| 07 back stack | 7.23 | 2.99 | 1.07 | 6.8× |
| 09 JavaScript | 7.33 | 3.67 | 1.02 | 7.2× |
| 10 repeat while / retry | 21.50 | 12.32 | 3.61 | 6.0× |

The per-flow sums are below the suite wall time. The difference is runner start-up, driver set-up and report writing.
On A that is about 2.4 s for the whole suite.

### Per-flow seconds, S3 (median)

| Flow | A (UI login) | B (UI login) | Cui (UI login) | C (restored) |
|---|---|---|---|---|
| profile shows the user | 21.23 | 7.88 | 2.48 | 0.76 |
| basics counter | 21.81 | 8.54 | 2.54 | 0.83 |
| confirm dialog | 25.28 | 9.35 | 2.65 | 0.90 |
| form submit | 26.32 | 9.59 | 2.76 | 0.99 |
| log out | 23.01 | 9.70 | 2.59 | 0.84 |
| one-time login + `saveAppState` | — | — | — | 2.47 |

### S4 parallel

C ran 14 flows on 4 droidsims in 8.2 s, less than the 10.8 s its single droidsim takes for 7 flows. A on one emulator
took 190.1 s, which is about 2 × S2. B took 85.7 s.

## Memory

| What | RSS | Footprint |
|---|---|---|
| Emulator (qemu), after cold boot + one suite (S1, 6 samples) | 5.61 to 5.66 GB | 3.04 to 3.10 GB |
| Emulator after ~45 min of S2 to S4 runs (main run) | 14.1 GB | 12.0 GB |
| Emulator after ~10 min of extra B rounds | 9.4 GB | 6.9 GB |
| One droidsim (engine + adbd + android-cli wrapper), S1 | 0.43 GB | 0.35 GB |
| Four droidsims after S4 | 1.83 GB total (0.45 to 0.47 each) | 1.46 GB total |
| Runner peak RSS (`/usr/bin/time -l`, S2 + S3 median) | A 426 MB, B 37 MB, C 35 MB | |

The emulator's host memory grows while it runs. The guest has 2 GB, but the host process held 14 GB after the main
run. One fresh emulator (5.6 GB) is still 13× one droidsim, and three times all four droidsims of S4.

## What this does not show

- **Scrolling.** Flow 04 (`scrollUntilVisible` over a long list) is left out on purpose. Swipes dominate it on every
  tool, and the gain on droidsim is small (15.1 s A vs 13.7 s C in the earlier 10-flow benchmark). The fork's emulator
  path is slower than Maestro there (24.3 s).
- **Google Play Services and real-device features.** droidsim cannot run Google Maps, fused location, Play
  billing, camera, real GPS, deep links into other apps, or R8-minified builds under test. Suites that need these still need an
  emulator or a phone, where this fork is the B column: about 2 to 2.5× faster than Maestro, not 9 to 23×.
- **Different Android builds.** A and B run API 36, C runs API 37 under apksim, so this is not the same OS image.
- **App-state snapshots are experimental and droidsim-only.** S3's C column needs `restoreAppState`, which Maestro
  does not have. Without it (Cui) droidsim alone gives 9.2× over A on S3.
- **B's flakiness.** On the emulator, B had one failed flow in 6 of its 18 timed S2 to S4 runs (S1: 0 of 3). Each time a tap was
  dropped, so the next screen never opened ("Show Dialog", the login screen, the form). A and C passed every run.
  Those runs are listed and excluded from B's medians.
- **The setting.** It is one machine, a small sample app and 3 runs per setup, with other work on the host. Spread
  within a setup was at most 4 % for A and 2 % for C.
- **Not a fresh CI image.** The emulator kept its user data, so S1 has no driver installs. On a fresh CI image, A and B
  would also pay for installing their on-device drivers.
