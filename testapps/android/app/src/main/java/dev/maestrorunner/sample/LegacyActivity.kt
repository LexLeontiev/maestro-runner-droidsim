package dev.maestrorunner.sample

import android.app.Activity
import android.os.Bundle
import android.widget.Button
import android.widget.EditText
import android.widget.TextView

/** Classic View screen for resource-id selectors. */
class LegacyActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_legacy)
        val input = findViewById<EditText>(R.id.legacy_input)
        val result = findViewById<TextView>(R.id.legacy_result)
        findViewById<Button>(R.id.legacy_button).setOnClickListener {
            result.text = "Legacy: ${input.text}"
        }
    }
}
