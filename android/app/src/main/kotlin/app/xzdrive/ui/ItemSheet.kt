package app.xzdrive.ui

import android.app.DownloadManager
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Environment
import android.webkit.MimeTypeMap
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.OfflinePin
import androidx.compose.runtime.collectAsState
import app.xzdrive.offline
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.LockOpen
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.Star
import androidx.compose.material.icons.outlined.StarBorder
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import androidx.navigation.NavHostController
import app.xzdrive.data.Entry
import app.xzdrive.data.friendly
import app.xzdrive.data.join
import app.xzdrive.data.parentOf
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.serialization.json.add
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import java.io.File
import java.util.UUID

fun mimeOf(name: String): String =
    MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext(name)) ?: "application/octet-stream"

/** Starts a system download of the file into Downloads. */
fun saveToPhone(context: Context, url: String, name: String) {
    val dm = context.getSystemService(DownloadManager::class.java)
    val req = DownloadManager.Request(Uri.parse(url))
        .setTitle(name)
        .setMimeType(mimeOf(name))
        .setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
        .setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name)
    dm.enqueue(req)
}

enum class Hand { Share, OpenWith }

/** Hands a downloaded copy to another app. */
fun handOff(context: Context, file: File, name: String, how: Hand) {
    val uri = FileProvider.getUriForFile(context, context.packageName + ".files", file)
    val mime = mimeOf(name)
    val intent = when (how) {
        Hand.Share -> Intent(Intent.ACTION_SEND).setType(mime).putExtra(Intent.EXTRA_STREAM, uri)
        Hand.OpenWith -> Intent(Intent.ACTION_VIEW).setDataAndType(uri, mime)
    }.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    val chooser = Intent.createChooser(intent, if (how == Hand.Share) "Share $name" else "Open $name with")
    try {
        context.startActivity(chooser)
    } catch (_: ActivityNotFoundException) {
        // Nothing to open it with; the chooser normally says so itself.
    }
}

/** Old shared copies are cleared each time, so the cache doesn't grow. */
fun sharedCopy(context: Context, name: String): File {
    val root = File(context.cacheDir, "shared")
    root.listFiles()?.forEach { it.deleteRecursively() }
    return File(File(root, UUID.randomUUID().toString()), name)
}

/** Downloads a file for Share / Open with, showing progress. */
@Composable
fun FetchDialog(e: Entry, how: Hand, onDone: () -> Unit) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    var got by remember { mutableLongStateOf(0L) }
    var job by remember { mutableStateOf<Job?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(e.path) {
        // Kept on the phone: hand that over directly.
        ctx.offline.copyOf(e.path)?.let { f ->
            handOff(ctx, f, e.name, how)
            onDone()
            return@LaunchedEffect
        }
        job = scope.launch {
            val dest = sharedCopy(ctx, e.name)
            app.guard {
                val url = app.api.link(e.path)
                app.api.download(url, dest) { got = it }
            }.onSuccess { handOff(ctx, dest, e.name, how) }
                .onFailure { if (it !is kotlinx.coroutines.CancellationException) snack.showSnackbar(it.friendly()) }
            onDone()
        }
    }
    AlertDialog(
        onDismissRequest = {},
        title = { Text("Getting ${e.name}") },
        text = {
            Column {
                if (e.size > 0) {
                    LinearProgressIndicator(progress = { (got.toFloat() / e.size).coerceIn(0f, 1f) }, modifier = Modifier.fillMaxWidth())
                } else {
                    LinearProgressIndicator(Modifier.fillMaxWidth())
                }
                Text("${formatSize(got)} of ${formatSize(e.size)}", Modifier.padding(top = 8.dp), style = MaterialTheme.typography.bodySmall)
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onClick = { job?.cancel(); onDone() }) { Text("Cancel") } },
    )
}

@Composable
private fun SheetRow(icon: ImageVector, label: String, color: Color = Color.Unspecified, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 24.dp, vertical = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, null, tint = if (color == Color.Unspecified) MaterialTheme.colorScheme.onSurface else color)
        Spacer(Modifier.width(18.dp))
        Text(label, color = color, style = MaterialTheme.typography.bodyLarge)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ItemSheet(e: Entry, nav: NavHostController, onDismiss: () -> Unit, onChanged: () -> Unit) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    var favorite by remember { mutableStateOf<Boolean?>(null) }
    var fetch by remember { mutableStateOf<Hand?>(null) }
    var renaming by remember { mutableStateOf(false) }
    var trashing by remember { mutableStateOf(false) }
    var sheetOpen by remember { mutableStateOf(true) }

    val offline = ctx.offline
    val pinned = offline.state.collectAsState().value.pins.any { it.path == e.path }
    LaunchedEffect(e.path) {
        favorite = runCatching { app.api.favorites().any { it.path == e.path } }.getOrNull()
    }

    fun act(done: String, block: suspend () -> Unit) {
        sheetOpen = false
        scope.launch {
            app.guard { block() }
                .onSuccess { snack.showSnackbar(done); onChanged() }
                .onFailure { snack.showSnackbar(it.friendly()) }
            onDismiss()
        }
    }

    if (sheetOpen) {
        ModalBottomSheet(onDismissRequest = onDismiss) {
            Column(Modifier.navigationBarsPadding().padding(bottom = 8.dp)) {
                Row(Modifier.padding(horizontal = 20.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Thumb(e)
                    Spacer(Modifier.width(14.dp))
                    Column {
                        Text(e.name, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.titleMedium)
                        val enc = if (e.encrypted) "Encrypted · " else ""
                        Text(enc + entryMeta(e), style = MaterialTheme.typography.bodySmall,
                            color = if (e.encrypted) encColor else MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                HorizontalDivider(Modifier.padding(top = 10.dp, bottom = 4.dp))
                if (!e.isDir) {
                    SheetRow(Icons.Outlined.Share, "Share…") { sheetOpen = false; fetch = Hand.Share }
                    SheetRow(Icons.AutoMirrored.Outlined.OpenInNew, "Open with…") { sheetOpen = false; fetch = Hand.OpenWith }
                    SheetRow(Icons.Outlined.Download, "Save to phone") {
                        act("Saving to Downloads") { saveToPhone(ctx, app.api.link(e.path, download = true), e.name) }
                    }
                }
                SheetRow(Icons.Outlined.Edit, "Rename") { sheetOpen = false; renaming = true }
                when (favorite) {
                    true -> SheetRow(Icons.Outlined.Star, "Remove from favorites") { act("Removed from favorites") { app.api.removeFavorite(e.path) } }
                    false -> SheetRow(Icons.Outlined.StarBorder, "Add to favorites") { act("Added to favorites") { app.api.addFavorite(e.path) } }
                    null -> {}
                }
                if (pinned) {
                    SheetRow(Icons.Outlined.OfflinePin, "Remove offline copy") { act("Removed from this phone") { offline.unpin(e.path) } }
                } else {
                    SheetRow(Icons.Outlined.DownloadForOffline, "Make available offline") {
                        act(if (offline.state.value.settings.wifiOnly) "Kept offline. It downloads on Wi-Fi." else "Kept offline. Downloading…") { offline.pin(e) }
                    }
                }
                if (e.isDir) {
                    SheetRow(Icons.Outlined.Lock, "Encrypt everything in it") {
                        act("Encrypting in the background. See Activity.") { convertFolder(app, e.path, true) }
                    }
                    SheetRow(Icons.Outlined.LockOpen, "Remove encryption from everything in it") {
                        act("Decrypting in the background. See Activity.") { convertFolder(app, e.path, false) }
                    }
                } else if (e.encrypted) {
                    SheetRow(Icons.Outlined.LockOpen, "Remove encryption") { act("Encryption removed") { app.api.convert(e.path, false) } }
                } else {
                    SheetRow(Icons.Outlined.Lock, "Encrypt") { act("Encrypted") { app.api.convert(e.path, true) } }
                }
                SheetRow(Icons.Outlined.Delete, "Move to trash", MaterialTheme.colorScheme.error) { sheetOpen = false; trashing = true }
            }
        }
    }

    fetch?.let { how -> FetchDialog(e, how) { fetch = null; onDismiss() } }
    if (renaming) {
        NameDialog("Rename", e.name, "Rename", onDismiss = { renaming = false; onDismiss() }) { n ->
            app.guard { app.api.move(e.path, join(parentOf(e.path), n)) }
                .onSuccess { renaming = false; onChanged(); onDismiss() }
                .onFailure { snack.showSnackbar(it.friendly()) }
        }
    }
    if (trashing) {
        AlertDialog(
            onDismissRequest = { trashing = false; onDismiss() },
            title = { Text("Move to trash?") },
            text = { Text("${e.name} can be restored from Trash for 30 days.") },
            confirmButton = {
                TextButton(onClick = { trashing = false; onDismiss(); trashWithUndo(app, snack, listOf(e), onChanged) }) {
                    Text("Move to trash", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = { TextButton(onClick = { trashing = false; onDismiss() }) { Text("Cancel") } },
        )
    }
}

private suspend fun convertFolder(app: AppState, path: String, encrypt: Boolean) {
    app.api.send("POST", "/v1/jobs/convert", buildJsonObject {
        putJsonArray("paths") { add(path) }
        put("encrypt", encrypt)
        put("setPolicy", true)
    })
}

/** Moves items to the trash one by one, then offers one Undo for all of them. */
fun trashWithUndo(app: AppState, snack: androidx.compose.material3.SnackbarHostState, list: List<Entry>, onChanged: () -> Unit) {
    app.bg.launch {
        val done = mutableListOf<app.xzdrive.data.TrashItem>()
        var why: String? = null
        for (e in list) {
            app.guard { app.api.trash(e.path) }.onSuccess { done += it }.onFailure { if (why == null) why = it.friendly() }
        }
        done.forEach { ListCache.map.remove(parentOf(it.path)) }
        onChanged()
        val failed = list.size - done.size
        if (done.isEmpty()) {
            snack.showSnackbar(why ?: "Couldn't move to trash")
            return@launch
        }
        val msg = (if (done.size == 1) "Moved “${done[0].name}” to trash" else "Moved ${count(done.size)} to trash") +
            (if (failed > 0) ". $failed failed: $why" else "")
        val r = snack.showSnackbar(msg, actionLabel = "Undo", duration = androidx.compose.material3.SnackbarDuration.Long)
        if (r == androidx.compose.material3.SnackbarResult.ActionPerformed) {
            for (t in done.asReversed()) {
                app.guard { app.api.restore(t.id) }.onFailure { snack.showSnackbar(it.friendly()) }
            }
            done.forEach { ListCache.map.remove(parentOf(it.path)) }
            onChanged()
        }
    }
}
