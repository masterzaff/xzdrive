package app.xzdrive.ui

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import app.xzdrive.uploads
import app.xzdrive.data.Upload
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.DropdownMenu
import androidx.compose.runtime.collectAsState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.Logout
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.Archive
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.automirrored.outlined.DriveFileMove
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.LockOpen
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.runtime.Composable
import androidx.compose.material.icons.outlined.Backup
import app.xzdrive.backups
import app.xzdrive.offline
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.navigation.NavHostController
import app.xzdrive.data.Entry
import app.xzdrive.data.Job
import app.xzdrive.data.SearchResult
import app.xzdrive.data.friendly
import app.xzdrive.data.parentOf
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

// ---------- search ----------

@Composable
fun SearchScreen(nav: NavHostController) {
    val app = LocalApp.current
    var q by rememberSaveable { mutableStateOf("") }
    var result by remember { mutableStateOf<SearchResult?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var again by remember { mutableIntStateOf(0) }
    val sel = remember { Selection() }
    val scope = rememberCoroutineScope()
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { focus.requestFocus() }
    LaunchedEffect(q, again) {
        if (q.isBlank()) {
            result = null
            return@LaunchedEffect
        }
        delay(250) // typing pause
        app.guard { app.api.search(q.trim()) }
            .onSuccess { result = it; error = null }
            .onFailure { error = it.friendly() }
    }
    val hits = result?.results.orEmpty().map { h -> Entry(path = h.path, name = h.name, isDir = h.isDir, size = -1, modTime = "") }
    Column(Modifier.fillMaxSize()) {
        if (sel.active) SelectionBar(sel, hits, onChanged = { scope.launch { delay(500); again++ } })
        else Row(Modifier.padding(horizontal = 4.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            IconButton(onClick = { nav.popBackStack() }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, "Back") }
            TextField(
                value = q,
                onValueChange = { q = it },
                placeholder = { Text("Search all drives") },
                singleLine = true,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                trailingIcon = { if (q.isNotEmpty()) IconButton(onClick = { q = "" }) { Icon(Icons.Outlined.Close, "Clear") } },
                shape = RoundedCornerShape(28.dp),
                colors = TextFieldDefaults.colors(
                    focusedIndicatorColor = Color.Transparent,
                    unfocusedIndicatorColor = Color.Transparent,
                ),
                modifier = Modifier.weight(1f).padding(end = 12.dp).focusRequester(focus),
            )
        }
        val r = result
        when {
            error != null -> ErrorBox(error!!)
            r == null -> {}
            r.results.isEmpty() -> ErrorBox(if (r.indexing) "Nothing yet. Some drives are still being indexed." else "No matches.")
            else -> LazyColumn(Modifier.fillMaxSize()) {
                itemsIndexed(r.results, key = { i, h -> "${h.path}#$i" }) { i, h ->
                    val e = hits[i]
                    SelectableRow(e, sel, meta = crumb(parentOf(h.path))) { nav.open(e) }
                }
                if (r.truncated) item {
                    Text("Showing the first ${r.results.size}. Type more to narrow it down.",
                        Modifier.padding(16.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
    }
}

// ---------- activity ----------

private fun JsonObject.str(k: String) = this[k]?.jsonPrimitive?.contentOrNull
private fun JsonObject.bool(k: String) = this[k]?.jsonPrimitive?.booleanOrNull == true
private fun JsonObject.arr(k: String): JsonArray = (this[k] as? JsonArray) ?: JsonArray(emptyList())
private fun base(p: String) = p.trimEnd('/').substringAfterLast('/')

/** Title and icon for a job, like the web app's Activity panel. */
private fun describe(j: Job): Pair<String, ImageVector> = when (j.kind) {
    "transfer" -> {
        val items = j.params.arr("items")
        val move = j.params.bool("move")
        val first = items.firstOrNull()?.jsonObject
        val what = if (items.size == 1) base(first?.str("from") ?: "") else "${items.size} items"
        val to = first?.str("to")?.let { crumb(parentOf(it)) } ?: ""
        "${if (move) "Move" else "Copy"} $what to $to" to (if (move) Icons.AutoMirrored.Outlined.DriveFileMove else Icons.Outlined.ContentCopy)
    }
    "convert" -> {
        val paths = j.params.arr("paths")
        val enc = j.params.bool("encrypt")
        val what = if (paths.size == 1) base(paths[0].jsonPrimitive.content) else "${paths.size} items"
        "${if (enc) "Encrypt" else "Decrypt"} $what" to (if (enc) Icons.Outlined.Lock else Icons.Outlined.LockOpen)
    }
    "backup" -> "Back up xzdrive" to Icons.Outlined.Archive
    else -> j.kind to Icons.Outlined.Archive
}

private fun status(j: Job): String {
    val p = j.progress
    val skipped = if (p.skippedCount > 0) " · ${p.skippedCount} skipped" else ""
    return when (j.state) {
        "running" -> if (p.items > 0) "${p.itemsDone} of ${p.items} · ${formatSize(p.bytesDone)} of ${formatSize(p.bytes)}$skipped" else "Starting…"
        "queued" -> if (j.nextRunAt != null) "Trying again soon" + (j.reason?.let { " · $it" } ?: "") else "Waiting"
        "done" -> (if (p.items > 0) "${p.items} files · ${formatSize(p.bytes)}" else "Done") + skipped
        "canceled" -> "Canceled"
        else -> j.reason ?: "Failed"
    }
}

@Composable
fun ActivityScreen() {
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    var jobs by remember { mutableStateOf<List<Job>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }

    suspend fun load() {
        app.guard { app.api.jobs() }.onSuccess { jobs = it; error = null }.onFailure { error = it.friendly() }
    }
    // Quick while something runs, slow otherwise.
    LaunchedEffect(Unit) {
        while (true) {
            load()
            delay(if (jobs.orEmpty().any { it.active }) 2_000 else 15_000)
        }
    }

    val ctx = LocalContext.current
    val ups by ctx.uploads.all.collectAsState()
    val phone = ups.sortedWith(compareBy<Upload> { !it.active }.thenByDescending { it.at })
    var menu by remember { mutableStateOf(false) }

    Column(Modifier.fillMaxSize()) {
        XzTopBar("Activity") {
            if (phone.any { it.finished || it.state == Upload.State.Waiting }) {
                IconButton(onClick = { menu = true }) { Icon(Icons.Outlined.MoreVert, "More") }
                DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                    DropdownMenuItem(text = { Text("Clear finished uploads") }, onClick = { menu = false; ctx.uploads.clearFinished() })
                }
            }
        }
        val js = jobs
        when {
            phone.isEmpty() && js == null && error != null -> ErrorBox(error!!) { scope.launch { load() } }
            phone.isEmpty() && js == null -> Loading()
            phone.isEmpty() && js.isNullOrEmpty() -> ErrorBox("Nothing running. Uploads, copies, moves, encryption and backups show up here.")
            else -> LazyColumn(Modifier.fillMaxSize()) {
                if (phone.isNotEmpty()) {
                    item { SectionLabel("On this phone") }
                    items(phone, key = { "u:" + it.id }) { UploadRow(it) }
                    item { SectionLabel("On the server") }
                }
                if (js == null) item { if (error != null) ErrorBox(error!!) { scope.launch { load() } } else Loading() }
                else if (js.isEmpty()) item {
                    Text("Nothing running.", Modifier.padding(16.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                else items(js, key = { it.id }) { j ->
                    val (title, icon) = describe(j)
                    Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 10.dp, bottom = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                        Icon(icon, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                        Spacer(Modifier.width(16.dp))
                        Column(Modifier.weight(1f)) {
                            Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(status(j), maxLines = 2, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall,
                                color = if (j.state == "failed") MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                            if (j.state == "running" && j.progress.bytes > 0) {
                                LinearProgressIndicator(
                                    progress = { (j.progress.bytesDone.toFloat() / j.progress.bytes).coerceIn(0f, 1f) },
                                    modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
                                )
                            }
                        }
                        when {
                            j.state == "done" -> Icon(Icons.Outlined.CheckCircle, "Done", tint = encColor, modifier = Modifier.padding(12.dp))
                            j.state == "failed" || j.state == "canceled" || (j.state == "queued" && j.nextRunAt != null) ->
                                IconButton(onClick = { scope.launch { app.guard { app.api.retryJob(j.id) }.onFailure { snack.showSnackbar(it.friendly()) }; load() } }) {
                                    Icon(Icons.Outlined.Refresh, "Retry")
                                }
                            j.active -> IconButton(onClick = { scope.launch { app.guard { app.api.cancelJob(j.id) }; load() } }) {
                                Icon(Icons.Outlined.Close, "Cancel")
                            }
                        }
                    }
                }
            }
        }
    }
}

// ---------- settings ----------

@Composable
private fun SettingRow(icon: ImageVector, title: String, sub: String? = null, tint: Color = Color.Unspecified, onClick: (() -> Unit)? = null, trailing: @Composable () -> Unit = {}) {
    Row(
        Modifier.fillMaxWidth().let { if (onClick != null) it.clickable(onClick = onClick) else it }.padding(horizontal = 16.dp, vertical = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, null, tint = if (tint == Color.Unspecified) MaterialTheme.colorScheme.onSurfaceVariant else tint)
        Spacer(Modifier.width(18.dp))
        Column(Modifier.weight(1f)) {
            Text(title)
            if (sub != null) Text(sub, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        trailing()
    }
}

@Composable
fun SettingsScreen(nav: NavHostController) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    val st = app.status
    LaunchedEffect(Unit) { app.refreshStatus() }

    Column(Modifier.fillMaxSize()) {
        XzTopBar("Settings")
        LazyColumn(Modifier.fillMaxSize()) {
            item {
                SettingRow(Icons.Outlined.Dns, app.api.serverText.removePrefix("https://"),
                    "Signed in" + (st?.version?.takeIf { it.isNotEmpty() }?.let { " · server $it" } ?: ""))
            }
            item { SectionLabel("Server") }
            item {
                when (st?.encryption) {
                    "unlocked" -> SettingRow(Icons.Outlined.LockOpen, "Encryption", "Unlocked", tint = encColor) {
                        OutlinedButton(onClick = {
                            scope.launch {
                                app.guard { app.api.lock() }.onFailure { snack.showSnackbar(it.friendly()) }
                                app.refreshStatus()
                            }
                        }) { Text("Lock now") }
                    }
                    "locked" -> SettingRow(Icons.Outlined.Lock, "Encryption", "Locked: encrypted files can't be opened") {
                        OutlinedButton(onClick = { app.askUnlock = true }) { Text("Unlock") }
                    }
                    else -> SettingRow(Icons.Outlined.Lock, "Encryption", st?.encryption ?: "…")
                }
            }
            item {
                SettingRow(Icons.AutoMirrored.Outlined.OpenInNew, "Drives, backups and app passwords", "Open the web app", onClick = {
                    // The web app often lives on its own host (drive.… next to the API's xzd-api.…).
                    val web = st?.webUrl?.takeIf { it.isNotBlank() } ?: app.api.serverText
                    runCatching { ctx.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(web))) }
                })
            }
            item { SectionLabel("This phone") }
            item {
                val n = ctx.backups.settings.collectAsState().value
                SettingRow(Icons.Outlined.Backup, "Folder backup",
                    when {
                        n.folders.isEmpty() -> "Back up phone folders, like DCIM/Camera"
                        !n.enabled -> "Off"
                        else -> "${n.folders.size} folder" + (if (n.folders.size == 1) "" else "s") + (if (n.wifiOnly) " · Wi-Fi only" else "")
                    },
                    onClick = { nav.navigate(Routes.BACKUP) })
            }
            item {
                SettingRow(Icons.AutoMirrored.Outlined.Logout, "Sign out", tint = MaterialTheme.colorScheme.error, onClick = {
                    ListCache.map.clear()
                    scope.launch {
                        ctx.offline.clearAll()
                        app.api.signOut()
                    }
                })
            }
            item {
                Text(
                    "Showing xzdrive in other apps' file pickers comes in a next version.",
                    Modifier.padding(16.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
    }
}
