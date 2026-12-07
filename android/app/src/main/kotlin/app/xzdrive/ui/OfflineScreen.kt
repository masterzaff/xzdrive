package app.xzdrive.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.Sync
import androidx.compose.material.icons.outlined.Wifi
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.navigation.NavHostController
import app.xzdrive.data.Offline
import app.xzdrive.data.OfflinePin
import app.xzdrive.data.OfflineSettings
import app.xzdrive.data.parentOf
import app.xzdrive.offline
import kotlinx.coroutines.launch
import java.time.Instant

private const val GB = 1L shl 30

/** What's kept on this phone, grouped by what was pinned, and the sync settings. */
@Composable
fun OfflineScreen(nav: NavHostController) {
    val ctx = LocalContext.current
    val store = ctx.offline
    val st by store.state.collectAsState()
    val scope = rememberCoroutineScope()
    var menuFor by remember { mutableStateOf<String?>(null) }
    var removing by remember { mutableStateOf<OfflinePin?>(null) }

    fun set(block: (OfflineSettings) -> OfflineSettings) {
        scope.launch { store.settings(block) }
    }

    Column(Modifier.fillMaxSize()) {
        val sub = listOfNotNull(
            "${st.files.size} file" + (if (st.files.size == 1) "" else "s") + " · " + formatSize(st.used),
            if (st.lastSync > 0) "updated ${formatDate(Instant.ofEpochMilli(st.lastSync).toString())}" else null,
        ).joinToString(" · ")
        XzTopBar("Offline files", sub, onBack = { nav.popBackStack() }) {
            if (st.pins.isNotEmpty()) IconButton(onClick = { Offline.syncNow(ctx) }) { Icon(Icons.Outlined.Sync, "Update now") }
        }
        if (st.syncing) LinearProgressIndicator(Modifier.fillMaxWidth())
        LazyColumn(Modifier.fillMaxSize()) {
            listOfNotNull(
                st.lastError,
                if (st.skipped > 0) "${st.skipped} file" + (if (st.skipped == 1) " doesn't" else "s don't") + " fit the space limit" else null,
            ).forEach { msg ->
                item {
                    Text(msg, Modifier.padding(horizontal = 16.dp, vertical = 6.dp), style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.error)
                }
            }
            if (st.pins.isEmpty()) {
                item {
                    Text(
                        "Nothing kept on this phone yet. In a file's or folder's ⋮ menu, choose Make available offline.",
                        Modifier.padding(16.dp), color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
            st.pins.forEach { p ->
                val files = st.files.values.filter { it.pin == p.path }.sortedBy { it.path.lowercase() }
                item(key = "pin:${p.path}") {
                    Row(
                        Modifier.fillMaxWidth().clickable { menuFor = p.path }.padding(start = 16.dp, end = 4.dp, top = 14.dp, bottom = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Icon(if (p.isDir) Icons.Outlined.Folder else Icons.Outlined.Description, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                        Spacer(Modifier.width(14.dp))
                        Column(Modifier.weight(1f)) {
                            Text(p.path.substringAfterLast('/'), style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(
                                p.error ?: listOfNotNull(
                                    crumb(parentOf(p.path)),
                                    if (p.isDir) "${files.size} file" + (if (files.size == 1) "" else "s") else null,
                                    formatSize(files.sumOf { it.size }),
                                    if (files.isEmpty()) "waiting to download" else null,
                                ).joinToString(" · "),
                                style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                                color = if (p.error != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                        Box {
                            IconButton(onClick = { menuFor = p.path }) { Icon(Icons.Outlined.MoreVert, "More") }
                            DropdownMenu(expanded = menuFor == p.path, onDismissRequest = { menuFor = null }) {
                                DropdownMenuItem(text = { Text("Remove from this phone") }, onClick = { menuFor = null; removing = p })
                            }
                        }
                    }
                }
                if (p.isDir) {
                    items(files, key = { "file:${it.path}" }) { f ->
                        val rel = f.path.removePrefix(p.path).trim('/')
                        EntryRow(f.entry(), meta = formatSize(f.size) + (if ('/' in rel) " · " + rel.substringBeforeLast('/') else ""), onClick = { nav.open(f.entry()) })
                    }
                } else if (files.isNotEmpty()) {
                    item(key = "file:${files[0].path}") {
                        EntryRow(files[0].entry(), onClick = { nav.open(files[0].entry()) })
                    }
                }
            }
            item { SectionLabel("Updating") }
            item {
                Row(
                    Modifier.fillMaxWidth().clickable { set { it.copy(wifiOnly = !it.wifiOnly) } }.padding(horizontal = 16.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(Icons.Outlined.Wifi, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                    Spacer(Modifier.width(18.dp))
                    Column(Modifier.weight(1f)) {
                        Text("Wi-Fi only")
                        Text("Not on mobile data", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    Switch(checked = st.settings.wifiOnly, onCheckedChange = { v -> set { it.copy(wifiOnly = v) } })
                }
            }
            item {
                ChipRow("Check for changes", listOf(1 to "Every hour", 6 to "Every 6 hours", 24 to "Daily"), st.settings.everyHours) { v ->
                    set { it.copy(everyHours = v) }
                }
            }
            item {
                ChipRow("Space limit", listOf(0L to "None", GB to "1 GB", 5 * GB to "5 GB", 20 * GB to "20 GB"), st.settings.limitBytes) { v ->
                    set { it.copy(limitBytes = v) }
                }
            }
            item {
                Text(
                    "Copies are read-only and private to this app. Changes on the server are picked up at the next check; " +
                        "a file deleted on the server is removed here too.",
                    Modifier.padding(16.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
    }

    removing?.let { p ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text("Remove ${p.path.substringAfterLast('/')} from this phone?") },
            text = { Text("Only the copy on this phone is deleted. It stays on the server.") },
            confirmButton = {
                TextButton(onClick = { removing = null; scope.launch { store.unpin(p.path) } }) { Text("Remove") }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun <T> ChipRow(title: String, options: List<Pair<T, String>>, value: T, onPick: (T) -> Unit) {
    Column(Modifier.padding(horizontal = 16.dp, vertical = 6.dp)) {
        Text(title, style = MaterialTheme.typography.bodyMedium)
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            options.forEach { (v, label) -> FilterChip(selected = v == value, onClick = { onPick(v) }, label = { Text(label) }) }
        }
    }
}
