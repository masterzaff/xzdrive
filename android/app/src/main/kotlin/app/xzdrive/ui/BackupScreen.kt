package app.xzdrive.ui

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.DocumentsContract
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Backup
import androidx.compose.material.icons.outlined.BatteryChargingFull
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.LockOpen
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.PhotoLibrary
import androidx.compose.material.icons.outlined.Videocam
import androidx.compose.material.icons.outlined.Wifi
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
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
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.navigation.NavHostController
import app.xzdrive.backups
import app.xzdrive.data.BackupFolder
import app.xzdrive.data.Backups
import app.xzdrive.data.MediaFolder
import app.xzdrive.data.Mount
import app.xzdrive.data.Policy
import app.xzdrive.data.Transfer
import app.xzdrive.data.Upload
import app.xzdrive.data.friendly
import app.xzdrive.uploads
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private val mediaPerms: Array<String> = if (Build.VERSION.SDK_INT >= 33) {
    arrayOf(Manifest.permission.READ_MEDIA_IMAGES, Manifest.permission.READ_MEDIA_VIDEO)
} else {
    arrayOf(Manifest.permission.READ_EXTERNAL_STORAGE)
}

private enum class MediaAccess { All, Some, None }

private fun mediaAccess(ctx: Context): MediaAccess {
    fun has(p: String) = ContextCompat.checkSelfPermission(ctx, p) == PackageManager.PERMISSION_GRANTED
    return when {
        mediaPerms.all { has(it) } -> MediaAccess.All
        Build.VERSION.SDK_INT >= 34 && has(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED) -> MediaAccess.Some
        else -> MediaAccess.None
    }
}

/** "primary:Documents/Notes" → "Documents/Notes". */
private fun treeLabel(tree: Uri): String =
    runCatching { DocumentsContract.getTreeDocumentId(tree) }.getOrNull()
        ?.substringAfter(':')?.trim('/')?.ifEmpty { "Phone storage" } ?: "Folder"

private fun lastName(label: String) = label.trimEnd('/').substringAfterLast('/').ifEmpty { "Phone" }

@Composable
fun BackupScreen(nav: NavHostController) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    val store = ctx.backups
    val s by store.settings.collectAsState()
    val uploads by ctx.uploads.all.collectAsState()
    var access by remember { mutableStateOf(mediaAccess(ctx)) }
    LifecycleResumeEffect(Unit) {
        access = mediaAccess(ctx)
        onPauseOrDispose {}
    }
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { access = mediaAccess(ctx) }
    var adding by remember { mutableStateOf(false) }
    var editing by remember { mutableStateOf<BackupFolder?>(null) }
    var removing by remember { mutableStateOf<BackupFolder?>(null) }
    var menuFor by remember { mutableStateOf<String?>(null) }

    fun set(block: (app.xzdrive.data.BackupSettings) -> app.xzdrive.data.BackupSettings) {
        scope.launch { store.change(block) }
    }

    Column(Modifier.fillMaxSize()) {
        XzTopBar("Folder backup", "Phone folders copied to xzdrive", onBack = { nav.popBackStack() })
        LazyColumn(Modifier.fillMaxSize()) {
            item {
                ToggleRow(Icons.Outlined.Backup, "Back up these folders", "New and changed files are sent; nothing is ever deleted on the server", s.enabled) { v ->
                    set { it.copy(enabled = v) }
                }
            }
            val needsMedia = s.folders.any { it.mediaPath != null }
            if (needsMedia && access != MediaAccess.All) {
                item {
                    Notice(
                        if (access == MediaAccess.Some) "Only the photos you picked are visible to xzdrive, so the rest aren't backed up."
                        else "xzdrive needs access to photos and videos to back up media folders.",
                        "Allow all",
                    ) { ask.launch(mediaPerms) }
                }
            }
            item { SectionLabel("Folders") }
            if (s.folders.isEmpty()) {
                item {
                    Text(
                        "Nothing backed up yet. Add a folder, such as DCIM/Camera, and pick where it goes.",
                        Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                        style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
            items(s.folders, key = { it.id }) { f ->
                val waiting = uploads.count { it.backupOf == f.id && it.active }
                val held = uploads.count { it.backupOf == f.id && it.state == Upload.State.Waiting }
                val failed = uploads.count { it.backupOf == f.id && it.state == Upload.State.Failed }
                val done = uploads.count { it.backupOf == f.id && it.state == Upload.State.Done }
                val backedUp by produceState(-1, f.id, done) { value = store.ledger(f.id).size }
                FolderRow(
                    f,
                    status = listOfNotNull(
                        if (backedUp >= 0) "${"%,d".format(backedUp)} backed up" else null,
                        if (waiting > 0) "$waiting sending" else null,
                        if (held > 0) "$held waiting for unlock" else null,
                        if (failed > 0) "$failed failed (see Activity)" else null,
                        f.lastError?.let { "Last check failed: $it" },
                        if (f.lastScan > 0 && f.lastError == null) "checked ${formatDate(java.time.Instant.ofEpochMilli(f.lastScan).toString())}" else null,
                    ).joinToString(" · "),
                    menuOpen = menuFor == f.id,
                    onMenu = { menuFor = f.id },
                    onMenuClose = { menuFor = null },
                    onEdit = { menuFor = null; editing = f },
                    onRemove = { menuFor = null; removing = f },
                )
            }
            item {
                Row(Modifier.padding(16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = { adding = true }) {
                        Icon(Icons.Outlined.CreateNewFolder, null, Modifier.size(18.dp))
                        Spacer(Modifier.width(8.dp))
                        Text("Add folder")
                    }
                    if (s.folders.isNotEmpty() && s.enabled) {
                        OutlinedButton(onClick = {
                            Backups.runNow(ctx)
                            scope.launch {
                                snack.showSnackbar(
                                    if (Backups.allowedNow(ctx)) "Checking the folders" else "Checking when " +
                                        listOfNotNull(if (s.wifiOnly) "on Wi-Fi" else null, if (s.charging) "charging" else null).joinToString(" and "),
                                )
                            }
                        }) { Text("Back up now") }
                    }
                }
            }
            item { SectionLabel("When") }
            item {
                ToggleRow(Icons.Outlined.Wifi, "Wi-Fi only", "Not on mobile data", s.wifiOnly) { v -> set { it.copy(wifiOnly = v) } }
            }
            item {
                ToggleRow(Icons.Outlined.BatteryChargingFull, "Only while charging", null, s.charging) { v -> set { it.copy(charging = v) } }
            }
            item {
                ToggleRow(Icons.Outlined.Videocam, "Include videos", null, s.videos) { v -> set { it.copy(videos = v) } }
            }
            item {
                Text(
                    "Each folder's files are encrypted or not by the setting of the server folder they go to. " +
                        "Your own uploads go first; backups wait while the phone has other work.",
                    Modifier.padding(16.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
    }

    if (adding) {
        AddBackupSheet(
            access = access,
            askMedia = { ask.launch(mediaPerms) },
            onDismiss = { adding = false },
        )
    }
    editing?.let { f ->
        DestinationDialog(
            title = "Change destination",
            from = f.label,
            initial = f.target,
            moveOld = true,
            onDismiss = { editing = null },
        ) { target, move ->
            editing = null
            if (target == f.target) return@DestinationDialog
            app.bg.launch {
                store.updateFolder(f.id) { it.copy(target = target) }
                if (move) {
                    app.guard { app.api.transfer(true, listOf(Transfer(f.target, target, replace = true))) }
                        .onSuccess { snack.showSnackbar("Moving what's backed up to ${crumb(target)}. See Activity.") }
                        .onFailure { snack.showSnackbar("New files go to ${crumb(target)}. Moving the old ones failed: ${it.friendly()}") }
                } else {
                    snack.showSnackbar("New files go to ${crumb(target)}")
                }
            }
        }
    }
    removing?.let { f ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text("Stop backing up ${f.label}?") },
            text = { Text("Files already on the server stay in ${crumb(f.target)}. Uploads still waiting are cancelled.") },
            confirmButton = {
                TextButton(onClick = {
                    removing = null
                    app.bg.launch {
                        store.remove(f.id)
                        ctx.uploads.all.value.filter { it.backupOf == f.id && !it.finished }.forEach { ctx.uploads.cancel(it.id, app.api) }
                    }
                }) { Text("Stop", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun ToggleRow(icon: ImageVector, title: String, sub: String?, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable { onChange(!checked) }.padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.width(18.dp))
        Column(Modifier.weight(1f)) {
            Text(title)
            if (sub != null) Text(sub, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Switch(checked = checked, onCheckedChange = onChange)
    }
}

@Composable
private fun Notice(text: String, action: String, onAction: () -> Unit) {
    Row(
        Modifier.padding(horizontal = 16.dp, vertical = 6.dp).fillMaxWidth()
            .background(MaterialTheme.colorScheme.errorContainer, RoundedCornerShape(12.dp))
            .padding(start = 12.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onErrorContainer)
        TextButton(onClick = onAction) { Text(action) }
    }
}

@Composable
private fun FolderRow(
    f: BackupFolder,
    status: String,
    menuOpen: Boolean,
    onMenu: () -> Unit,
    onMenuClose: () -> Unit,
    onEdit: () -> Unit,
    onRemove: () -> Unit,
) {
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onMenu).heightIn(min = 64.dp).padding(start = 16.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(if (f.mediaPath != null) Icons.Outlined.PhotoLibrary else Icons.Outlined.Folder, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.width(18.dp))
        Column(Modifier.weight(1f)) {
            Text(f.label, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text("→ ${crumb(f.target)}", maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall)
            if (status.isNotEmpty()) {
                Text(status, maxLines = 2, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall,
                    color = if (f.lastError != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        Box {
            IconButton(onClick = onMenu) { Icon(Icons.Outlined.MoreVert, "More") }
            DropdownMenu(expanded = menuOpen, onDismissRequest = onMenuClose) {
                DropdownMenuItem(text = { Text("Change destination") }, onClick = onEdit)
                DropdownMenuItem(text = { Text("Stop backing up", color = MaterialTheme.colorScheme.error) }, onClick = onRemove)
            }
        }
    }
}

/** Step 1: which phone folder. Step 2: where it goes. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AddBackupSheet(access: MediaAccess, askMedia: () -> Unit, onDismiss: () -> Unit) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    val store = ctx.backups
    val s by store.settings.collectAsState()
    var picked by remember { mutableStateOf<BackupFolder?>(null) }
    val folders by produceState<List<MediaFolder>?>(null, access, s.videos) {
        value = if (access == MediaAccess.None) emptyList() else withContext(Dispatchers.IO) { runCatching { store.mediaFolders(s.videos) }.getOrDefault(emptyList()) }
    }
    val tree = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        runCatching { ctx.contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
        val label = treeLabel(uri)
        picked = BackupFolder(label = label, treeUri = uri.toString(), target = "")
    }

    val p = picked
    if (p != null) {
        DestinationDialog(
            title = "Back up ${p.label}",
            from = p.label,
            initial = null,
            folder = p,
            onDismiss = { picked = null },
        ) { target, existingToo ->
            val f = p.copy(target = target)
            onDismiss()
            app.bg.launch {
                if (!existingToo) {
                    // Only files from now on: note what's there as already done.
                    val now = withContext(Dispatchers.IO) { runCatching { store.scan(f, store.settings.value.videos) }.getOrDefault(emptyList()) }
                    store.change { it.copy(folders = it.folders + f) }
                    store.record(f.id, now.associate { it.key to it.stamp })
                } else {
                    store.change { it.copy(folders = it.folders + f) }
                }
                Backups.runNow(ctx)
                snack.showSnackbar("Backing up ${f.label} to ${crumb(target)}")
            }
        }
        return
    }

    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.navigationBarsPadding().padding(bottom = 8.dp)) {
            Text("Which folder on this phone?", Modifier.padding(horizontal = 20.dp, vertical = 4.dp), style = MaterialTheme.typography.titleMedium)
            HorizontalDivider(Modifier.padding(top = 8.dp))
            LazyColumn(Modifier.heightIn(max = 460.dp)) {
                if (access == MediaAccess.None) {
                    item { Notice("Allow access to photos and videos to see the media folders.", "Allow", askMedia) }
                }
                val list = folders
                if (list == null) item { Box(Modifier.fillMaxWidth().padding(24.dp)) { Text("Looking…") } }
                list.orEmpty().forEach { m ->
                    val already = s.folders.any { it.mediaPath == m.path }
                    item(key = m.path) {
                        Row(
                            Modifier.fillMaxWidth().clickable(enabled = !already) {
                                picked = BackupFolder(label = m.path.trimEnd('/'), mediaPath = m.path, target = "")
                            }.padding(horizontal = 20.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Icon(Icons.Outlined.PhotoLibrary, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                            Spacer(Modifier.width(16.dp))
                            Column(Modifier.weight(1f)) {
                                Text(m.path.trimEnd('/'))
                                Text(if (already) "Already backed up" else "${"%,d".format(m.count)} photos and videos",
                                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                        }
                    }
                }
                item {
                    Row(
                        Modifier.fillMaxWidth().clickable { tree.launch(null) }.padding(horizontal = 20.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Icon(Icons.Outlined.Folder, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                        Spacer(Modifier.width(16.dp))
                        Column {
                            Text("Other folder…")
                            Text("Any folder, documents too (pick it in the system picker)", style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                }
            }
        }
    }
}

/**
 * Picks the server folder: a drive and a path under it, created on the first
 * upload. Shows which encryption setting the files will follow there. For a
 * new backup the switch is "also the files already here"; for a change it is
 * "move what's already backed up".
 */
@Composable
private fun DestinationDialog(
    title: String,
    from: String,
    initial: String?,
    folder: BackupFolder? = null,
    moveOld: Boolean = false,
    onDismiss: () -> Unit,
    onSave: (target: String, flag: Boolean) -> Unit,
) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val mounts by produceState<List<Mount>?>(null) { value = runCatching { app.api.mounts().filter { it.available } }.getOrDefault(emptyList()) }
    var drive by remember { mutableStateOf(initial?.trim('/')?.substringBefore('/')) }
    var sub by remember { mutableStateOf(initial?.trim('/')?.substringAfter('/', "") ?: "Backups/Phone/${lastName(from)}") }
    var flag by remember { mutableStateOf(!moveOld) }
    var policy by remember { mutableStateOf<Policy?>(null) }
    var existing by remember { mutableIntStateOf(-1) }
    LaunchedEffect(mounts) { if (drive == null) drive = mounts?.firstOrNull()?.name }
    val clean = sub.split('/').map { it.trim() }.filter { it.isNotEmpty() && it != "." && it != ".." }.joinToString("/")
    val target = drive?.let { if (clean.isEmpty()) "/$it" else "/$it/$clean" }
    LaunchedEffect(target) {
        policy = null
        if (target == null) return@LaunchedEffect
        delay(300)
        policy = runCatching { app.api.policy(target) }.getOrNull()
    }
    if (folder != null) {
        LaunchedEffect(folder.id) {
            existing = withContext(Dispatchers.IO) { runCatching { ctx.backups.scan(folder, ctx.backups.settings.value.videos).size }.getOrDefault(-1) }
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text("Drive", style = MaterialTheme.typography.labelLarge)
                val ms = mounts
                when {
                    ms == null -> Text("Loading drives…", style = MaterialTheme.typography.bodySmall)
                    ms.isEmpty() -> Text("No drive can be reached right now.", color = MaterialTheme.colorScheme.error)
                    else -> Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.fillMaxWidth()) {
                        ms.take(4).forEach { m -> FilterChip(selected = drive == m.name, onClick = { drive = m.name }, label = { Text(m.name) }) }
                    }
                }
                OutlinedTextField(
                    value = sub, onValueChange = { sub = it }, singleLine = true,
                    label = { Text("Folder on that drive") },
                    supportingText = { Text("Created if it isn't there") },
                )
                target?.let { t ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        val enc = policy?.encrypt
                        Icon(if (enc == true) Icons.Outlined.Lock else Icons.Outlined.LockOpen, null, Modifier.size(16.dp),
                            tint = if (enc == true) encColor else MaterialTheme.colorScheme.onSurfaceVariant)
                        Spacer(Modifier.width(6.dp))
                        Text(
                            when (enc) {
                                null -> crumb(t)
                                true -> "Files will be encrypted" + (policy?.from?.let { " (set on ${crumb(it)})" } ?: "")
                                false -> "Files will be stored plain" + (policy?.from?.let { " (set on ${crumb(it)})" } ?: "")
                            },
                            style = MaterialTheme.typography.bodySmall,
                        )
                    }
                }
                Row(Modifier.fillMaxWidth().clickable { flag = !flag }, verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(checked = flag, onCheckedChange = { flag = it })
                    Text(
                        if (moveOld) "Move what's already backed up there too"
                        else if (existing >= 0) "Also back up the ${"%,d".format(existing)} files already here"
                        else "Also back up the files already here",
                        style = MaterialTheme.typography.bodyMedium,
                    )
                }
            }
        },
        confirmButton = {
            TextButton(enabled = target != null && clean.isNotEmpty(), onClick = { onSave(target!!, flag) }) { Text("Save") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}
