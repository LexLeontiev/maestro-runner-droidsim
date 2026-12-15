# Login-gated benchmark suite (scenario S3 of `scripts/bench-showcase.sh`)

Five short flows that each start logged in, then check or do one thing.

- `ui/` logs in through the UI at the start of every flow (`subflows/login_ui.yaml`), the usual Maestro practice.
  Runs on Maestro and on maestro-runner, on any device.
- `restore/` is the same five flows with one line changed: `subflows/login_restore.yaml` starts from an app-state
  snapshot (EXPERIMENTAL, droidsim only, see `docs/experimental-app-state.md`). Run `setup/save_login.yaml` once
  first; the benchmark counts that run in the time.

`diff -r ui restore` shows only the login line and the flow name.
