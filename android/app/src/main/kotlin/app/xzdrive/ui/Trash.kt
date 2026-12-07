package app.xzdrive.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.DeleteForever
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.RestoreFromTrash
import androidx.compose.material.icons.outlined.SelectAll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.navigation.NavHostController
import app.xzdrive.data.TrashItem
import app.xzdrive.data.friendly
import app.xzdrive.data.parentOf
import kotlinx.coroutines.launch
import java.time.Duration
import java.time.Instant

private const val KEEP_DAYS = 30L

/** "Deleted 3 Mar · 27 days left", or why it can't be touched now. */
private fun trashMeta(t: TrashItem): String {
    if (!t.available) return "Its drive can't be reached right now"
    val left = runCatching {
        KEEP_DAYS - Duration.between(Instant.parse(t.deletedAt), Instant.now()).toDays()
    }.getOrNull()
    val days = when {
        left == null -> null
        left <= 1 -> "gone within a day"
        else -> "$left days left"
    }
    val size = if (t.isDir) null else formatSize(t.size)
    return listOfNotNull("Deleted ${formatDate(t.deletedAt)}", days, size).joinToString(" · ")
}

/**
 * Everything moved to the trash, across drives, newest first. Items can be
 * put back where they were or deleted for good; long-press selects several.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TrashScreen(nav: NavHostController) {
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    var items by remember { mutableStateOf<List<TrashItem>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    var menuFor by remember { mutableStateOf<String?>(null) }
    var purging by remember { mutableStateOf<List<TrashItem>?>(null) }
    var emptying by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    val sel = remember { mutableStateMapOf<String, TrashItem>() }

    suspend fun load() {
        app.guard { app.api.trashList() }
            .onSuccess { items = it; error = null; sel.keys.retainAll(it.map { t -> t.id }.toSet()) }
            .onFailure { error = it.friendly() }
    }
    LaunchedEffect(Unit) { load() }
    BackHandler(enabled = sel.isNotEmpty()) { sel.clear() }

    /** One call per item, then a summary and a fresh list. */
    fun each(list: List<TrashItem>, done: (Int) -> String, block: suspend (TrashItem) -> Unit) {
        sel.clear()
        busy = true
        scope.launch {
            var failed = 0
            var why: String? = null
            for (t in list) {
                app.guard { block(t) }.onFailure { failed++; if (why == null) why = it.friendly() }
            }
            ListCache.map.clear() // restored items show up wherever they were
            load()
            busy = false
            val ok = list.size - failed
            snack.showSnackbar(
                when {
                    failed == 0 -> done(ok)
                    ok == 0 -> why!!
                    else -> "${done(ok)}. $failed failed: $why"
                },
            )
        }
    }

    fun restore(list: List<TrashItem>) = each(list, {
        if (list.size == 1 && it == 1) "Restored “${list[0].name}” to ${crumb(parentOf(list[0].path))}" else "Restored ${count(it)}"
    }) { app.api.restore(it.id) }

    Column(Modifier.fillMaxSize()) {
        val list = items.orEmpty()
        if (sel.isNotEmpty()) {
            TopAppBar(
                windowInsets = WindowInsets(0, 0, 0, 0),
                navigationIcon = { IconButton(onClick = { sel.clear() }) { Icon(Icons.Outlined.Close, "Done") } },
                title = { Text("${sel.size} selected") },
                actions = {
                    if (sel.size < list.size) {
                        IconButton(onClick = { list.forEach { sel[it.id] = it } }) { Icon(Icons.Outlined.SelectAll, "Select all") }
                    }
                    IconButton(onClick = { restore(sel.values.toList()) }) { Icon(Icons.Outlined.RestoreFromTrash, "Restore") }
                    IconButton(onClick = { purging = sel.values.toList() }) { Icon(Icons.Outlined.DeleteForever, "Delete for good") }
                },
            )
        } else {
            XzTopBar("Trash", "Deleted for good after $KEEP_DAYS days", onBack = { nav.popBackStack() }) {
                if (list.isNotEmpty()) {
                    IconButton(onClick = { menu = true }) { Icon(Icons.Outlined.MoreVert, "More") }
                    DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                        DropdownMenuItem(
                            text = { Text("Empty trash") },
                            leadingIcon = { Icon(Icons.Outlined.DeleteForever, null) },
                            onClick = { menu = false; emptying = true },
                        )
                    }
                }
            }
        }
        PullToRefreshBox(isRefreshing = refreshing, modifier = Modifier.weight(1f), onRefresh = {
            scope.launch { refreshing = true; load(); refreshing = false }
        }) {
            val l = items
            when {
                l == null && error != null -> ErrorBox(error!!) { scope.launch { load() } }
                l == null -> Loading()
                l.isEmpty() -> ErrorBox("The trash is empty.")
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    // Grouped by drive, newest first within each.
                    l.groupBy { it.path.trim('/').substringBefore('/') }.forEach { (drive, group) ->
                        item(key = "drive:$drive") { SectionLabel(drive) }
                        items(group, key = { it.id }) { t ->
                            TrashRow(
                                t,
                                selected = if (sel.isEmpty()) null else t.id in sel,
                                menuOpen = menuFor == t.id,
                                onClick = {
                                    when {
                                        sel.isNotEmpty() -> if (sel.remove(t.id) == null) sel[t.id] = t
                                        t.available -> menuFor = t.id
                                    }
                                },
                                onLongClick = { if (sel.remove(t.id) == null) sel[t.id] = t },
                                onMenuClose = { menuFor = null },
                                onRestore = { menuFor = null; restore(listOf(t)) },
                                onPurge = { menuFor = null; purging = listOf(t) },
                            )
                        }
                    }
                }
            }
        }
    }

    if (busy) {
        AlertDialog(onDismissRequest = {}, title = { Text("Working…") }, text = { androidx.compose.material3.LinearProgressIndicator(Modifier.fillMaxWidth()) }, confirmButton = {})
    }
    purging?.let { list ->
        AlertDialog(
            onDismissRequest = { purging = null },
            title = { Text(if (list.size == 1) "Delete “${list[0].name}” for good?" else "Delete ${count(list.size)} for good?") },
            text = { Text("This can't be undone.") },
            confirmButton = {
                TextButton(onClick = {
                    purging = null
                    each(list, { "Deleted ${count(it)} for good" }) { app.api.purge(it.id) }
                }) { Text("Delete for good", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { purging = null }) { Text("Cancel") } },
        )
    }
    if (emptying) {
        AlertDialog(
            onDismissRequest = { emptying = false },
            title = { Text("Empty the trash?") },
            text = { Text("Everything in it is deleted for good. Items on drives that can't be reached now are kept. This can't be undone.") },
            confirmButton = {
                TextButton(onClick = {
                    emptying = false
                    busy = true
                    scope.launch {
                        app.guard { app.api.emptyTrash() }
                            .onSuccess { snack.showSnackbar("Trash emptied") }
                            .onFailure { snack.showSnackbar(it.friendly()) }
                        load()
                        busy = false
                    }
                }) { Text("Empty trash", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { emptying = false }) { Text("Cancel") } },
        )
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun TrashRow(
    t: TrashItem,
    selected: Boolean?,
    menuOpen: Boolean,
    onClick: () -> Unit,
    onLongClick: () -> Unit,
    onMenuClose: () -> Unit,
    onRestore: () -> Unit,
    onPurge: () -> Unit,
) {
    val dim = if (t.available) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error
    Row(
        Modifier
            .fillMaxWidth()
            .then(if (selected == true) Modifier.background(MaterialTheme.colorScheme.secondaryContainer) else Modifier)
            .combinedClickable(onClick = onClick, onLongClick = onLongClick)
            .heightIn(min = 60.dp)
            .padding(start = 16.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            Modifier.size(40.dp).clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surfaceVariant),
            contentAlignment = Alignment.Center,
        ) {
            if (selected == true) {
                Icon(Icons.Filled.CheckCircle, "Selected", tint = MaterialTheme.colorScheme.primary, modifier = Modifier.size(30.dp))
            } else {
                Icon(kindOf(t.name, t.isDir).icon(), null, tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(22.dp))
            }
        }
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(t.name, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge, modifier = Modifier.weight(1f, fill = false))
                if (t.encrypted) {
                    Spacer(Modifier.width(4.dp))
                    Icon(Icons.Outlined.Lock, "Encrypted", tint = encColor, modifier = Modifier.size(14.dp))
                }
            }
            Text(trashMeta(t), maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall, color = dim)
            Text("From ${crumb(parentOf(t.path))}", maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Box {
            if (selected == null) {
                IconButton(onClick = onClick, enabled = t.available) { Icon(Icons.Outlined.MoreVert, "More") }
            } else {
                Spacer(Modifier.width(12.dp))
            }
            DropdownMenu(expanded = menuOpen, onDismissRequest = onMenuClose) {
                DropdownMenuItem(text = { Text("Restore") }, leadingIcon = { Icon(Icons.Outlined.RestoreFromTrash, null) }, onClick = onRestore)
                DropdownMenuItem(
                    text = { Text("Delete for good", color = MaterialTheme.colorScheme.error) },
                    leadingIcon = { Icon(Icons.Outlined.DeleteForever, null, tint = MaterialTheme.colorScheme.error) },
                    onClick = onPurge,
                )
            }
        }
    }
}
