package dev.maestrorunner.sample

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay

// How long the simulated network calls take.
private const val DELAY_MS = 1500L

/**
 * UI that changes some time after a tap, as a network call would: the cases
 * where a check for absence must not resolve early (settle mode, e2e flows
 * 13_delayed_ui and 14_delayed_gone).
 *
 * - "Load data": a spinner for 1.5 s, then "Data loaded" and an "Acknowledge" button.
 * - "Load quietly": nothing on screen moves for 1.5 s, then "Quiet data loaded".
 * - "Save": "Saving…" with a spinner for 1.5 s, then it goes away and "Saved" plus a
 *   "Mark done" button appear.
 */
@Composable
fun DelayedScreen() {
    var loading by rememberSaveable { mutableStateOf(false) }
    var loaded by rememberSaveable { mutableStateOf(false) }
    var acked by rememberSaveable { mutableStateOf(false) }
    var quietLoading by rememberSaveable { mutableStateOf(false) }
    var quietLoaded by rememberSaveable { mutableStateOf(false) }
    var saving by rememberSaveable { mutableStateOf(false) }
    var saved by rememberSaveable { mutableStateOf(false) }
    var done by rememberSaveable { mutableStateOf(false) }

    LaunchedEffect(loading) {
        if (loading) {
            delay(DELAY_MS)
            loading = false
            loaded = true
        }
    }
    LaunchedEffect(quietLoading) {
        if (quietLoading) {
            delay(DELAY_MS)
            quietLoading = false
            quietLoaded = true
        }
    }
    LaunchedEffect(saving) {
        if (saving) {
            delay(DELAY_MS)
            saving = false
            saved = true
        }
    }

    Column(Modifier.padding(16.dp)) {
        Text("Delayed Screen", style = MaterialTheme.typography.headlineMedium)

        Button({ loading = true }, Modifier.testTag("load_data")) { Text("Load data") }
        if (loading) {
            Row {
                CircularProgressIndicator(Modifier.size(24.dp).testTag("loading_spinner"))
                Text("Loading…", Modifier.padding(start = 8.dp))
            }
        }
        if (loaded) {
            Text("Data loaded", Modifier.testTag("data_loaded"))
            Button({ acked = true }, Modifier.testTag("acknowledge")) { Text("Acknowledge") }
        }
        if (acked) Text("Acknowledged")

        Button({ quietLoading = true }, Modifier.testTag("load_quiet")) { Text("Load quietly") }
        if (quietLoaded) Text("Quiet data loaded")

        Button({ saving = true }, Modifier.testTag("save")) { Text("Save") }
        if (saving) {
            Row(Modifier.testTag("saving_banner")) {
                CircularProgressIndicator(Modifier.size(24.dp))
                Text("Saving…", Modifier.padding(start = 8.dp))
            }
        }
        if (saved) {
            Text("Saved")
            Button({ done = true }, Modifier.testTag("mark_done")) { Text("Mark done") }
        }
        if (done) Text("Done")
    }
}
