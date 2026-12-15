package dev.maestrorunner.sample

import android.content.Context
import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay

/**
 * A tiny login for the app-state e2e flows (15/16): the signed-in user
 * persists in SharedPreferences, so a restored snapshot starts logged in.
 */
object Session {
    private fun prefs(context: Context) = context.getSharedPreferences("session", Context.MODE_PRIVATE)

    fun user(context: Context): String? = prefs(context).getString("user", null)

    fun signIn(context: Context, user: String) {
        prefs(context).edit().putString("user", user).commit()
    }

    fun signOut(context: Context) {
        prefs(context).edit().remove("user").commit()
    }
}

/** Home-screen entry: "Login", or "Logged in as <user>" when signed in. */
@Composable
fun LoginNavButton() {
    val context = LocalContext.current
    val user = remember { Session.user(context) }
    Button(
        { context.startActivity(Intent(context, LoginActivity::class.java)) },
        Modifier.fillMaxWidth().padding(top = 8.dp).testTag("nav_login"),
    ) { Text(if (user == null) "Login" else "Logged in as $user") }
}

class LoginActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            MaterialTheme {
                Surface(
                    modifier = Modifier
                        .fillMaxSize()
                        .semantics { testTagsAsResourceId = true },
                ) { LoginScreen() }
            }
        }
    }
}

@Composable
private fun LoginScreen() {
    val context = LocalContext.current
    var user by rememberSaveable { mutableStateOf(Session.user(context)) }
    var name by rememberSaveable { mutableStateOf("") }
    var password by rememberSaveable { mutableStateOf("") }
    var signingIn by rememberSaveable { mutableStateOf(false) }

    // Simulates the sign-in request a real app sends (1 s).
    LaunchedEffect(signingIn) {
        if (signingIn) {
            delay(1000)
            Session.signIn(context, name)
            user = name
            signingIn = false
        }
    }

    Column(Modifier.padding(16.dp)) {
        Text("Login Screen", style = MaterialTheme.typography.headlineMedium)
        val current = user
        when {
            current != null -> {
                Text("Welcome, $current", Modifier.testTag("login_welcome"))
                Button(
                    { Session.signOut(context); user = null },
                    Modifier.testTag("login_logout"),
                ) { Text("Log out") }
            }
            signingIn -> Text("Signing in…", Modifier.testTag("login_progress"))
            else -> {
                OutlinedTextField(
                    name, { name = it },
                    Modifier.fillMaxWidth().testTag("login_user"),
                    label = { Text("Username") },
                )
                OutlinedTextField(
                    password, { password = it },
                    Modifier.fillMaxWidth().testTag("login_password"),
                    label = { Text("Password") },
                    visualTransformation = PasswordVisualTransformation(),
                )
                Button(
                    { if (name.isNotBlank() && password.isNotBlank()) signingIn = true },
                    Modifier.testTag("login_submit"),
                ) { Text("Sign in") }
            }
        }
    }
}
