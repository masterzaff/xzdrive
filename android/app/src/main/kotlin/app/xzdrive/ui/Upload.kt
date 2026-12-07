package app.xzdrive.ui

import android.Manifest
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.FileUpload
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.PhotoCamera
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import app.xzdrive.data.Picked
import app.xzdrive.data.Policy
import app.xzdrive.data.Upload
import app.xzdrive.data.Uploads
import app.xzdrive.data.friendly
import app.xzdrive.data.join
import app.xzdrive.uploads
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.time.LocalDateTime
import java.time.format.DateTimeFormatter
import java.util.UUID

/** Files shared from other apps, waiting for a folder; and a request to show Activity. */
object Inbox {
    var shared by mutableStateOf<List<Uri>>(emptyList())
    var sharedTitle by mutableStateOf<String?>(null)
    var showActivity by mutableStateOf(false)

    fun share(uris: List<Uri>, title: String?) {
        shared = uris
        sharedTitle = title
    }

    fun clear() {
        shared = emptyList()
        sharedTitle = null
    }
}

/** "a.txt" → "a (1).txt", the first free name (same rule as the server and web app). */
fun uniqueName(name: String, taken: Set<String>): String {
    if (name !in taken) return name
    val dot = name.lastIndexOf('.')
    val (base, ext) = if (dot > 0) name.substring(0, dot) to name.substring(dot) else name to ""
    var n = 1
    while (true) {
        val c = "$base ($n)$ext"
        if (c !in taken) return c
        n++
    }
}

internal enum class Clash(val label: String) { KeepBoth("Keep both"), Replace("Replace"), Skip("Skip") }

/** Uploads into one folder: reads the picks, asks about name clashes, then queues them. */
class Uploader internal constructor(
    val start: (uris: List<Uri>, encrypt: Boolean?) -> Unit,
)

@Composable
fun rememberUploader(dir: String, onQueued: () -> Unit = {}): Uploader {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var ask by remember { mutableStateOf<Triple<List<Picked>, Set<String>, Boolean?>?>(null) }
    var full by remember { mutableStateOf<Pair<Triple<String, Long, Long>, () -> Unit>?>(null) }
    val notify = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {}

    fun queue(picked: List<Picked>, taken: Set<String>, how: Clash, encrypt: Boolean?) {
        busy = true
        scope.launch {
            val names = taken.toMutableSet()
            val plan = mutableListOf<Pair<Picked, String>>()
            val batch = mutableSetOf<String>()
            for (p in picked) {
                val clash = p.name in taken
                if (clash && how == Clash.Skip) continue
                // Two picks with one name never overwrite each other.
                val name = if ((clash && how == Clash.KeepBoth) || p.name in batch) uniqueName(p.name, names + batch) else p.name
                batch += name
                names += name
                plan += p to join(dir, name)
            }
            runCatching { ctx.uploads.add(plan, encrypt) }
                .onSuccess {
                    if (plan.isNotEmpty()) {
                        snack.showSnackbar(if (plan.size == 1) "Uploading ${plan[0].second.substringAfterLast('/')}" else "Uploading ${plan.size} files")
                        onQueued()
                    }
                }
                .onFailure { snack.showSnackbar(it.friendly()) }
            busy = false
        }
    }

    val uploader = remember(dir) {
        Uploader { uris, encrypt ->
            if (uris.isEmpty()) return@Uploader
            if (Build.VERSION.SDK_INT >= 33 &&
                ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
            ) {
                notify.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
            busy = true
            scope.launch {
                val picked = withContext(Dispatchers.IO) { uris.mapNotNull { Uploads.describe(ctx, it) } }
                if (picked.size < uris.size) snack.showSnackbar("${uris.size - picked.size} couldn't be read")
                val taken = app.guard { app.api.list(dir).entries.map { it.name }.toSet() }
                    .getOrElse { snack.showSnackbar(it.friendly()); busy = false; return@launch }
                // Warn when the drive reports less free space than this needs (it may still be wrong: quotas count differently).
                val drive = dir.trim('/').substringBefore('/')
                val free = runCatching { app.api.mounts().firstOrNull { it.name == drive }?.usage?.free }.getOrNull()
                val need = picked.sumOf { it.size.coerceAtLeast(0) }
                busy = false
                val go = { if (picked.any { it.name in taken }) ask = Triple(picked, taken, encrypt) else queue(picked, taken, Clash.Replace, encrypt) }
                if (free != null && need > free) full = Triple(drive, need, free) to go else go()
            }
        }
    }

    if (busy) {
        AlertDialog(
            onDismissRequest = {},
            title = { Text("Preparing…") },
            text = { LinearProgressIndicator(Modifier.fillMaxWidth()) },
            confirmButton = {},
        )
    }
    full?.let { (info, go) ->
        val (drive, need, free) = info
        AlertDialog(
            onDismissRequest = { full = null },
            title = { Text("Not enough space on $drive") },
            text = { Text("This needs ${formatSize(need)}, and $drive has ${formatSize(free)} free. The upload will likely fail.") },
            confirmButton = { TextButton(onClick = { full = null; go() }) { Text("Upload anyway") } },
            dismissButton = { TextButton(onClick = { full = null }) { Text("Cancel") } },
        )
    }
    ask?.let { (picked, taken, encrypt) ->
        val clashes = picked.filter { it.name in taken }
        var how by remember { mutableStateOf(Clash.KeepBoth) }
        AlertDialog(
            onDismissRequest = { ask = null },
            title = { Text(if (clashes.size == 1) "“${clashes[0].name}” is already here" else "${clashes.size} names are already here") },
            text = {
                Column {
                    Clash.entries.forEach { c ->
                        Row(
                            Modifier.fillMaxWidth().clickable { how = c }.padding(vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            RadioButton(selected = how == c, onClick = { how = c })
                            Column {
                                Text(c.label)
                                Text(
                                    when (c) {
                                        Clash.KeepBoth -> "Upload as “${uniqueName(clashes[0].name, taken)}”"
                                        Clash.Replace -> "Overwrite the files already there"
                                        Clash.Skip -> if (clashes.size == picked.size) "Upload nothing" else "Upload only the rest"
                                    },
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { ask = null; queue(picked, taken, how, encrypt) }) { Text("Upload") } },
            dismissButton = { TextButton(onClick = { ask = null }) { Text("Cancel") } },
        )
    }
    return uploader
}

/** The + sheet in a folder: pickers, camera, new folder, and the encryption choice. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AddSheet(dir: String, onNewFolder: () -> Unit, onDismiss: () -> Unit, uploader: Uploader) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    var policy by remember { mutableStateOf<Policy?>(null) }
    var encrypt by remember { mutableStateOf<Boolean?>(null) } // null: follow the folder
    LaunchedEffect(dir) { policy = runCatching { app.api.policy(dir) }.getOrNull() }
    val effective = encrypt ?: policy?.encrypt ?: false

    val files = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) {
        uploader.start(it, encrypt)
        onDismiss()
    }
    val media = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia()) {
        uploader.start(it, encrypt)
        onDismiss()
    }
    var shot by remember { mutableStateOf<File?>(null) }
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { ok ->
        val f = shot
        if (ok && f != null && f.length() > 0) uploader.start(listOf(Uri.fromFile(f)), encrypt) else f?.parentFile?.deleteRecursively()
        onDismiss()
    }

    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.navigationBarsPadding().padding(bottom = 8.dp)) {
            val why = when (policy?.source) {
                null -> ""
                "folder" -> if (policy!!.from == dir) "folder setting" else "from ${crumb(policy!!.from ?: dir)}"
                "mount" -> "drive setting"
                else -> "default"
            }
            Text(
                "Add to ${dir.trimEnd('/').substringAfterLast('/')}" +
                    (policy?.let { " · " + (if (it.encrypt) "encrypted" else "not encrypted") + " ($why)" } ?: ""),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 20.dp, vertical = 4.dp),
            )
            AddRow(Icons.Outlined.FileUpload, "Upload files", "From the phone, or any app's files") { files.launch(arrayOf("*/*")) }
            AddRow(Icons.Outlined.Image, "Upload photos and videos", "From the gallery") {
                media.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
            }
            AddRow(Icons.Outlined.PhotoCamera, "Take a photo", null) {
                val stamp = LocalDateTime.now().format(DateTimeFormatter.ofPattern("yyyyMMdd_HHmmss"))
                val f = File(File(File(ctx.cacheDir, "camera"), UUID.randomUUID().toString()), "IMG_$stamp.jpg")
                f.parentFile!!.mkdirs()
                shot = f
                camera.launch(FileProvider.getUriForFile(ctx, ctx.packageName + ".files", f))
            }
            AddRow(Icons.Outlined.CreateNewFolder, "New folder", null) { onDismiss(); onNewFolder() }
            HorizontalDivider(Modifier.padding(vertical = 4.dp))
            Row(
                Modifier.fillMaxWidth().clickable { encrypt = !effective }.padding(horizontal = 24.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(Icons.Outlined.Lock, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                Spacer(Modifier.width(18.dp))
                Column(Modifier.weight(1f)) {
                    Text("Encrypt this upload")
                    Text(
                        if (encrypt == null) "Follows the folder setting" else "Overrides the folder setting once",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                Switch(checked = effective, onCheckedChange = { encrypt = it })
            }
        }
    }
}

@Composable
private fun AddRow(icon: ImageVector, title: String, sub: String?, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 24.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, null)
        Spacer(Modifier.width(18.dp))
        Column {
            Text(title)
            if (sub != null) Text(sub, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

/** Shown while files shared from another app wait for a folder. */
@Composable
fun ShareBar(dir: String?, onSave: (() -> Unit)?) {
    val n = Inbox.shared.size
    if (n == 0) return
    Surface(color = MaterialTheme.colorScheme.secondaryContainer) {
        Row(
            Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Text(if (n == 1) "Saving 1 shared file" else "Saving $n shared files", style = MaterialTheme.typography.titleSmall)
                Text(
                    if (dir == null) "Open the folder to save in" else "to ${crumb(dir)}",
                    style = MaterialTheme.typography.bodySmall,
                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            }
            TextButton(onClick = { Inbox.clear() }) { Text("Cancel") }
            if (onSave != null) Button(onClick = onSave) { Text("Save here") }
        }
    }
}

/** This phone's uploads, for the Activity tab. */
@Composable
fun UploadRow(u: Upload) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(kindOf(u.name, false).icon(), null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f)) {
            Text(
                when (u.state) {
                    Upload.State.Done -> "Uploaded ${u.name}"
                    Upload.State.Failed -> "Couldn't upload ${u.name}"
                    else -> "Uploading ${u.name}"
                },
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            val where = "to ${crumb(u.dir)}"
            val text = when (u.state) {
                Upload.State.Queued -> u.error?.let { "Waiting to retry: $it" } ?: "Waiting · $where"
                Upload.State.Uploading -> "$where · ${formatSize(u.sent)} of ${formatSize(u.size)}"
                Upload.State.Finalizing -> if (u.encrypted == true) "Encrypting and storing on the server…" else "Storing on the server…"
                Upload.State.Waiting -> u.error ?: "Waiting"
                Upload.State.Done -> "$where · ${formatSize(u.size)}" + if (u.encrypted == true) " · Encrypted" else ""
                Upload.State.Failed -> u.error ?: "Failed"
            }
            Text(
                text, maxLines = 2, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall,
                color = if (u.state == Upload.State.Failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
            )
            when (u.state) {
                Upload.State.Uploading -> LinearProgressIndicator(
                    progress = { if (u.size > 0) (u.sent.toFloat() / u.size).coerceIn(0f, 1f) else 0f },
                    modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
                )
                Upload.State.Finalizing -> LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 6.dp))
                else -> {}
            }
        }
        when (u.state) {
            Upload.State.Done -> Icon(Icons.Outlined.CheckCircle, "Done", tint = encColor, modifier = Modifier.padding(12.dp))
            Upload.State.Failed -> IconButton(onClick = { ctx.uploads.retry(u.id) }) { Icon(Icons.Outlined.Refresh, "Retry") }
            Upload.State.Waiting -> IconButton(onClick = { app.askUnlock = true }) { Icon(Icons.Outlined.Lock, "Unlock") }
            else -> IconButton(onClick = { ctx.uploads.cancel(u.id, app.api) }) { Icon(Icons.Outlined.Close, "Cancel", Modifier.size(20.dp)) }
        }
    }
}
