package dev.maestrorunner.sample

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            MaterialTheme {
                Surface(
                    modifier = Modifier
                        .fillMaxSize()
                        .semantics { testTagsAsResourceId = true },
                ) {
                    App(onOpenLegacy = { startActivity(Intent(this, LegacyActivity::class.java)) })
                }
            }
        }
    }
}

private const val HOME = "home"

@Composable
private fun App(onOpenLegacy: () -> Unit) {
    var screen by rememberSaveable { mutableStateOf(HOME) }
    BackHandler(enabled = screen != HOME) {
        screen = when (screen) {
            "stack3" -> "stack2"
            "stack2" -> "stack1"
            else -> HOME
        }
    }
    when (screen) {
        HOME -> HomeScreen(onOpenLegacy) { screen = it }
        "basics" -> BasicsScreen()
        "form" -> FormScreen()
        "list" -> ListScreen()
        "dialog" -> DialogScreen()
        "stack1" -> StackScreen(1, "stack2") { screen = it }
        "stack2" -> StackScreen(2, "stack3") { screen = it }
        "stack3" -> StackScreen(3, null) { screen = it }
        "delayed" -> DelayedScreen()
    }
}

@Composable
private fun HomeScreen(onOpenLegacy: () -> Unit, go: (String) -> Unit) {
    Column(Modifier.padding(16.dp)) {
        Text("Sample Home", style = MaterialTheme.typography.headlineMedium)
        NavButton("Basics", "nav_basics") { go("basics") }
        NavButton("Form", "nav_form") { go("form") }
        NavButton("Long List", "nav_list") { go("list") }
        NavButton("Dialog", "nav_dialog") { go("dialog") }
        NavButton("Legacy View", "nav_legacy") { onOpenLegacy() }
        NavButton("Stack", "nav_stack") { go("stack1") }
        NavButton("Delayed", "nav_delayed") { go("delayed") }
        LoginNavButton()
    }
}

@Composable
private fun NavButton(label: String, tag: String, onClick: () -> Unit) {
    Button(onClick, Modifier.fillMaxWidth().padding(top = 8.dp).testTag(tag)) { Text(label) }
}

@Composable
private fun BasicsScreen() {
    var count by rememberSaveable { mutableIntStateOf(0) }
    Column(Modifier.padding(16.dp)) {
        Text("Basics Screen", style = MaterialTheme.typography.headlineMedium)
        Text("Hello Maestro", Modifier.testTag("greeting"))
        Text("Count: $count", Modifier.testTag("counter"))
        Button(
            { count++ },
            Modifier.testTag("increment").semantics { contentDescription = "Increment counter" },
        ) { Text("Increment") }
        Button(
            { count = 0 },
            Modifier.testTag("reset").semantics { contentDescription = "Reset counter" },
        ) { Text("Reset") }
    }
}

@Composable
private fun FormScreen() {
    var name by rememberSaveable { mutableStateOf("") }
    var password by rememberSaveable { mutableStateOf("") }
    var agree by rememberSaveable { mutableStateOf(false) }
    var notify by rememberSaveable { mutableStateOf(false) }
    var submitted by rememberSaveable { mutableStateOf("") }
    Column(Modifier.padding(16.dp)) {
        Text("Form Screen", style = MaterialTheme.typography.headlineMedium)
        OutlinedTextField(
            name, { name = it }, Modifier.fillMaxWidth().testTag("name_field"),
            label = { Text("Name") }, singleLine = true,
        )
        OutlinedTextField(
            password, { password = it }, Modifier.fillMaxWidth().testTag("password_field"),
            label = { Text("Password") }, singleLine = true,
            visualTransformation = PasswordVisualTransformation(),
        )
        Row {
            Checkbox(agree, { agree = it }, Modifier.testTag("agree_checkbox"))
            Text("I agree", Modifier.padding(top = 12.dp))
        }
        Row {
            Switch(notify, { notify = it }, Modifier.testTag("notify_switch"))
            Text("Notifications", Modifier.padding(start = 8.dp, top = 4.dp))
        }
        Button(
            { submitted = "Submitted: $name agree=$agree notify=$notify" },
            Modifier.testTag("submit"),
        ) { Text("Submit") }
        Text(submitted, Modifier.testTag("submit_result"))
    }
}

@Composable
private fun ListScreen() {
    Column {
        Text("List Screen", Modifier.padding(16.dp), style = MaterialTheme.typography.headlineMedium)
        LazyColumn(Modifier.testTag("long_list")) {
            items((1..100).toList()) { n ->
                Text("Item $n", Modifier.fillMaxWidth().padding(16.dp))
            }
        }
    }
}

@Composable
private fun DialogScreen() {
    var show by rememberSaveable { mutableStateOf(false) }
    var result by rememberSaveable { mutableStateOf("No result") }
    Column(Modifier.padding(16.dp)) {
        Text("Dialog Screen", style = MaterialTheme.typography.headlineMedium)
        Button({ show = true }, Modifier.testTag("show_dialog")) { Text("Show Dialog") }
        Text(result, Modifier.testTag("dialog_result"))
    }
    if (show) {
        AlertDialog(
            onDismissRequest = { show = false },
            title = { Text("Confirm action") },
            text = { Text("Do you want to proceed?") },
            confirmButton = { TextButton({ show = false; result = "Result: OK" }) { Text("OK") } },
            dismissButton = { TextButton({ show = false; result = "Result: Cancel" }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun StackScreen(level: Int, next: String?, go: (String) -> Unit) {
    Column(Modifier.padding(16.dp)) {
        Text("Stack Level $level", style = MaterialTheme.typography.headlineMedium)
        if (next != null) {
            Text(
                "Go deeper",
                Modifier.clickable { go(next) }.padding(vertical = 12.dp).testTag("go_deeper"),
            )
        } else {
            Text("Bottom of stack")
        }
    }
}
