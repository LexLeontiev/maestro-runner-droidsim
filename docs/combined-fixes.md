# Fixes on the `combined-fixes` branch

This branch is [tajchert/maestro-runner-droidsim](https://github.com/tajchert/maestro-runner-droidsim) at `b855692`
with fixes for one use: running an app's existing Maestro flows on droidsim as a fast local check, instead of an
emulator. The flows were written for Maestro on an emulator and keep running there too, so the fixes make droidsim
behave as Maestro does on a device: wait as Maestro waits, read coordinates as Maestro reads them.

Each fix is one commit with unit tests (fakes, no live device). Upstream status as of 2026-12-28: droidsim support
is coming to [devicelab-dev/maestro-runner](https://github.com/devicelab-dev/maestro-runner) as an experimental
`apksim` driver, the driver alone first (pull request 322); settle mode and starting instances from the CLI are
planned as separate pull requests.

| Commit | What and why | Porting upstream |
|---|---|---|
| droidsim: wait for a focused text field before inputText | `inputText` without a selector typed right after the tap that opened a dialog or a bottom sheet, before its field had input focus: the text was lost or went to the window below. The client now waits up to 3 s for a window with input focus and an editable focused view. | droidsim client only: port onto the apksim client once pull request 322 is merged. |
| droidsim: wait for the screen to settle after a swipe and BACK | A step right after a swipe or BACK acted while the app still animated it (a second swipe on a card stack was lost, a tap hit a screen transition). After `input swipe` and BACK the client waits until frame counters and the view tree stay unchanged for 250 ms, at most 2 s, as Maestro waits for the app to settle. | droidsim client only; it overlaps with the planned settle mode, align with it. |
| droidsim: wait for the view tree to settle after a tap | A step right after a tap acted on a screen that was still changing (a list animating a row in, a screen reading data before the tap's write). Taps wait until the view tree stays the same for 250 ms, at most 2 s. Frames are left out: a looping animation would hold every tap. | Same as above. |
| uiautomator2: read swipe start and end without % as pixels | `swipe: {start: "400, 673", ...}` was read as 400% of the screen. Maestro reads coordinates without % as pixels; drag and drop to a pixel position in a list needs it. | Upstream pull request 311 makes the same change in every driver; drop this commit once it is merged. |
| droidsim: take the screen size from the app's display | On an instance of another device profile (phone-small, 720x1280) the driver used the default phone's 1080x2400: droidsim's `wm size` reports the default profile, and the control socket answers only while the app runs. The client keeps the display of its last view dump, and the driver takes the size from it. | The apksim driver of pull request 322 reads `wm size` the same way. A variant that keeps the shared uiautomator2 driver untouched: the droidsim shell shim answers `wm size` with the display of the last view dump. |

Tests of these fixes: `go test ./pkg/droidsim/ ./pkg/driver/droidsim/ ./pkg/driver/uiautomator2/ ./pkg/core/`.
