package app.xzdrive

import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.core.content.IntentCompat
import androidx.lifecycle.lifecycleScope
import app.xzdrive.ui.Inbox
import app.xzdrive.ui.XzNav
import app.xzdrive.ui.XzTheme
import kotlinx.coroutines.launch

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        lifecycleScope.launch { api.load() }
        if (savedInstanceState == null) handle(intent)
        setContent {
            XzTheme { XzNav() }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    private fun handle(intent: Intent?) {
        when (intent?.action) {
            Intent.ACTION_SEND -> {
                val uri = IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java)
                if (uri != null) Inbox.share(listOf(uri), intent.getStringExtra(Intent.EXTRA_TITLE))
            }
            Intent.ACTION_SEND_MULTIPLE -> {
                val uris = IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
                if (uris.isNotEmpty()) Inbox.share(uris, null)
            }
            SHOW_ACTIVITY -> Inbox.showActivity = true
        }
    }

    companion object {
        const val SHOW_ACTIVITY = "app.xzdrive.SHOW_ACTIVITY"
    }
}
