package app.xzdrive.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material.icons.outlined.OfflinePin
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material3.FloatingActionButton
import androidx.compose.runtime.collectAsState
import androidx.compose.ui.platform.LocalContext
import app.xzdrive.data.Upload
import app.xzdrive.uploads
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.History
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.StarBorder
import androidx.compose.material.icons.outlined.Storage
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.AssistChip
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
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
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.navigation.NavHostController
import app.xzdrive.data.Entry
import app.xzdrive.data.Mount
import app.xzdrive.data.friendly
import app.xzdrive.data.join
import app.xzdrive.data.parentOf
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Listings seen this session, so going back shows a folder at once. */
object ListCache {
    val map = mutableStateMapOf<String, List<Entry>>()
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun XzTopBar(
    title: String,
    subtitle: String? = null,
    onBack: (() -> Unit)? = null,
    actions: @Composable () -> Unit = {},
) {
    TopAppBar(
        windowInsets = WindowInsets(0, 0, 0, 0),
        navigationIcon = {
            if (onBack != null) IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, "Back") }
        },
        title = {
            Column {
                Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (!subtitle.isNullOrEmpty()) {
                    Text(subtitle, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        },
        actions = { actions() },
    )
}

@Composable
fun LockedBanner() {
    val app = LocalApp.current
    if (app.status?.locked != true) return
    Row(
        Modifier
            .padding(horizontal = 16.dp, vertical = 6.dp)
            .fillMaxWidth()
            .background(MaterialTheme.colorScheme.surfaceVariant, RoundedCornerShape(12.dp))
            .clickable { app.askUnlock = true }
            .padding(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Icons.Outlined.Lock, null, modifier = Modifier.size(18.dp))
        Spacer(Modifier.width(10.dp))
        Text("Encrypted files are locked.", modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
        Text("Unlock", style = MaterialTheme.typography.labelLarge)
    }
}

private fun mountIcon(m: Mount): ImageVector = when (m.type) {
    "drive" -> Icons.Outlined.Cloud
    "local" -> Icons.Outlined.Dns
    else -> Icons.Outlined.Storage
}

private fun mountMeta(m: Mount): String {
    val type = when (m.type) {
        "drive" -> "Google Drive"
        "local" -> "This server"
        "webdav" -> "WebDAV"
        else -> m.type
    }
    val free = m.usage?.free?.let { f -> m.usage.total?.let { "${formatSize(f)} free of ${formatSize(it)}" } ?: "${formatSize(f)} free" }
    return when {
        !m.available -> "$type · unavailable" + (m.error?.let { ": $it" } ?: "")
        else -> listOfNotNull(type, free, if (m.encryptDefault) "encrypts new files" else null).joinToString(" · ")
    }
}

@Composable
fun HomeScreen(nav: NavHostController) {
    val app = LocalApp.current
    val snack = LocalSnack.current
    var mounts by remember { mutableStateOf<List<Mount>?>(null) }
    var menuFor by remember { mutableStateOf<String?>(null) }
    var renaming by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    suspend fun load() {
        app.guard { app.api.mounts() }
            .onSuccess { mounts = it; error = null }
            .onFailure { error = it.friendly() }
    }
    LaunchedEffect(Unit) { load() }

    Column(Modifier.fillMaxSize()) {
        XzTopBar("Files", actions = {
            IconButton(onClick = { nav.navigate(Routes.SEARCH) }) { Icon(Icons.Outlined.Search, "Search") }
        })
        PullToRefreshBox(isRefreshing = refreshing, modifier = Modifier.weight(1f), onRefresh = {
            scope.launch {
                refreshing = true
                load()
                app.refreshStatus()
                refreshing = false
            }
        }) {
            LazyColumn(Modifier.fillMaxSize()) {
                item {
                    Row(Modifier.horizontalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 4.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        AssistChip(onClick = { nav.navigate(Routes.FAVORITES) }, label = { Text("Favorites") },
                            leadingIcon = { Icon(Icons.Outlined.StarBorder, null, Modifier.size(16.dp)) })
                        AssistChip(onClick = { nav.navigate(Routes.RECENT) }, label = { Text("Recent") },
                            leadingIcon = { Icon(Icons.Outlined.History, null, Modifier.size(16.dp)) })
                        AssistChip(onClick = { nav.navigate(Routes.OFFLINE) }, label = { Text("Offline") },
                            leadingIcon = { Icon(Icons.Outlined.OfflinePin, null, Modifier.size(16.dp)) })
                        AssistChip(onClick = { nav.navigate(Routes.TRASH) }, label = { Text("Trash") },
                            leadingIcon = { Icon(Icons.Outlined.Delete, null, Modifier.size(16.dp)) })
                    }
                }
                item { LockedBanner() }
                item { SectionLabel("Drives") }
                val ms = mounts
                when {
                    ms == null && error != null -> item { ErrorBox(error!!) { scope.launch { load() } } }
                    ms == null -> item { Loading() }
                    ms.isEmpty() -> item {
                        Text("No drives yet. Add one in the web app.", Modifier.padding(16.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    else -> items(ms, key = { it.name }) { m ->
                        val e = Entry(path = "/" + m.name, name = m.name, isDir = true, size = -1, modTime = "")
                        Row(
                            Modifier.fillMaxWidth().clickable(enabled = m.available) { nav.open(e) }
                                .padding(horizontal = 16.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Icon(mountIcon(m), null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                            Spacer(Modifier.width(18.dp))
                            Column(Modifier.weight(1f)) {
                                Text(m.name, style = MaterialTheme.typography.bodyLarge)
                                Text(
                                    mountMeta(m),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = if (m.available) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
                                    maxLines = 2, overflow = TextOverflow.Ellipsis,
                                )
                                m.usage?.fraction?.takeIf { m.available }?.let { f ->
                                    LinearProgressIndicator(
                                        progress = { f },
                                        modifier = Modifier.padding(top = 6.dp).fillMaxWidth().height(4.dp),
                                        color = if (f > 0.95f) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.primary,
                                        drawStopIndicator = {},
                                    )
                                }
                            }
                            Box {
                                IconButton(onClick = { menuFor = m.name }) { Icon(Icons.Outlined.MoreVert, "More") }
                                DropdownMenu(expanded = menuFor == m.name, onDismissRequest = { menuFor = null }) {
                                    DropdownMenuItem(
                                        text = { Text("Rename drive") },
                                        leadingIcon = { Icon(Icons.Outlined.Edit, null) },
                                        onClick = { menuFor = null; renaming = m.name },
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
        MoveBar(null)
        ShareBar(null, null)
    }

    renaming?.let { old ->
        NameDialog("Rename drive", old, "Rename", onDismiss = { renaming = null }) { to ->
            app.guard { app.api.renameMount(old, to) }
                .onSuccess {
                    renaming = null
                    ListCache.map.clear() // every path on it changed
                    load()
                    snack.showSnackbar("Renamed to $to")
                }
                .onFailure { snack.showSnackbar(it.friendly()) }
        }
    }
}

enum class Sort(val label: String) { Name("Name"), Newest("Newest first"), Largest("Largest first") }

fun sorted(es: List<Entry>, sort: Sort): List<Entry> {
    val byKind = compareBy<Entry> { !it.isDir }
    val rest: Comparator<Entry> = when (sort) {
        Sort.Name -> compareBy(String.CASE_INSENSITIVE_ORDER) { it.name }
        Sort.Newest -> compareByDescending { it.modTime }
        Sort.Largest -> compareByDescending<Entry> { it.size }.thenBy(String.CASE_INSENSITIVE_ORDER) { it.name }
    }
    return es.sortedWith(byKind.then(rest))
}

@Composable
fun FolderScreen(path: String, nav: NavHostController) {
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    val entries = ListCache.map[path]
    var error by remember(path) { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    var sort by rememberSaveable { mutableStateOf(Sort.Name) }
    var menu by remember { mutableStateOf(false) }
    var sheetFor by remember { mutableStateOf<Entry?>(null) }
    var newFolder by remember { mutableStateOf(false) }
    var adding by remember { mutableStateOf(false) }
    val ctx = LocalContext.current
    val uploads by ctx.uploads.all.collectAsState()
    val uploader = rememberUploader(path)
    val sel = remember(path) { Selection() }

    suspend fun load(refresh: Boolean = false) {
        // A stale listing is shown at once while the server fetches a new one.
        var tries = 0
        while (true) {
            val r = app.guard { app.api.list(path, refresh && tries == 0) }
            r.onFailure { error = it.friendly(); return }
            val l = r.getOrThrow()
            ListCache.map[path] = l.entries
            error = null
            if (!l.stale || tries >= 4) return
            delay(1500L shl tries)
            tries++
        }
    }
    LaunchedEffect(path) { load() }
    // Show uploads into this folder once the server has them.
    val doneHere = uploads.count { it.dir == path && it.state == Upload.State.Done }
    var seenDone by remember(path) { mutableStateOf(doneHere) }
    LaunchedEffect(doneHere) {
        if (doneHere > seenDone) load(true)
        seenDone = doneHere
    }

    val name = path.trimEnd('/').substringAfterLast('/')
    Box(Modifier.fillMaxSize()) {
    Column(Modifier.fillMaxSize()) {
        if (sel.active) SelectionBar(sel, entries.orEmpty(), onChanged = { scope.launch { load(true) } })
        else XzTopBar(name, crumb(path), onBack = { nav.popBackStack() }) {
            IconButton(onClick = { nav.navigate(Routes.SEARCH) }) { Icon(Icons.Outlined.Search, "Search") }
            IconButton(onClick = { menu = true }) { Icon(Icons.Outlined.MoreVert, "More") }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(text = { Text("New folder") }, leadingIcon = { Icon(Icons.Outlined.CreateNewFolder, null) },
                    onClick = { menu = false; newFolder = true })
                DropdownMenuItem(text = { Text("Refresh") }, onClick = {
                    menu = false
                    scope.launch { refreshing = true; load(true); refreshing = false }
                })
                Sort.entries.forEach { s ->
                    DropdownMenuItem(
                        text = { Text("Sort: ${s.label}") },
                        trailingIcon = { if (s == sort) Text("✓") },
                        onClick = { menu = false; sort = s },
                    )
                }
            }
        }
        PullToRefreshBox(isRefreshing = refreshing, modifier = Modifier.weight(1f), onRefresh = {
            scope.launch { refreshing = true; load(true); refreshing = false }
        }) {
            when {
                entries == null && error != null -> ErrorBox(error!!) { scope.launch { load() } }
                entries == null -> Loading()
                entries.isEmpty() -> ErrorBox("This folder is empty. Tap + to upload.")
                else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
                    // Some drives (Google Drive) allow two files with the same name, so the
                    // path alone isn't a unique key.
                    itemsIndexed(sorted(entries, sort), key = { i, e -> if (e.duplicate) "${e.path}#$i" else e.path }) { _, e ->
                        SelectableRow(e, sel, onMore = { sheetFor = e }) { nav.open(e) }
                    }
                    item { Spacer(Modifier.height(72.dp)) } // room for the + button
                }
            }
        }
        MoveBar(path) { scope.launch { load(true) } }
        ShareBar(path) {
            uploader.start(Inbox.shared, null)
            Inbox.clear()
        }
    }
    if (Inbox.shared.isEmpty() && Moving.items.isEmpty() && !sel.active) {
        FloatingActionButton(
            onClick = { adding = true },
            modifier = Modifier.align(Alignment.BottomEnd).padding(16.dp),
        ) { Icon(Icons.Outlined.Add, "Add") }
    }
    }

    if (adding) AddSheet(path, onNewFolder = { newFolder = true }, onDismiss = { adding = false }, uploader = uploader)

    sheetFor?.let { e ->
        ItemSheet(e, nav, onDismiss = { sheetFor = null }, onChanged = { scope.launch { load(true) } })
    }
    if (newFolder) {
        NameDialog(
            title = "New folder",
            initial = "",
            confirm = "Create",
            onDismiss = { newFolder = false },
        ) { n ->
            app.guard { app.api.mkdir(join(path, n)) }
                .onSuccess { newFolder = false; load(true) }
                .onFailure { snack.showSnackbar(it.friendly()) }
        }
    }
}

/** A dialog asking for a file or folder name. */
@Composable
fun NameDialog(title: String, initial: String, confirm: String, onDismiss: () -> Unit, onSubmit: suspend (String) -> Unit) {
    val scope = rememberCoroutineScope()
    var name by remember { mutableStateOf(initial) }
    var busy by remember { mutableStateOf(false) }
    val bad = name.isBlank() || name.contains('/') || name == "." || name == ".."
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text(title) },
        text = {
            OutlinedTextField(value = name, onValueChange = { name = it }, singleLine = true, label = { Text("Name") })
        },
        confirmButton = {
            TextButton(enabled = !bad && !busy && name != initial, onClick = {
                busy = true
                scope.launch { onSubmit(name.trim()); busy = false }
            }) { Text(confirm) }
        },
        dismissButton = { TextButton(onClick = onDismiss, enabled = !busy) { Text("Cancel") } },
    )
}

@Composable
private fun PathList(
    title: String,
    nav: NavHostController,
    load: suspend () -> List<Triple<String, Boolean, String>>, // path, isDir, meta
) {
    val app = LocalApp.current
    val scope = rememberCoroutineScope()
    val sel = remember { Selection() }
    var items by remember { mutableStateOf<List<Triple<String, Boolean, String>>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    suspend fun reload() {
        app.guard { load() }.onSuccess { items = it; error = null }.onFailure { error = it.friendly() }
    }
    LaunchedEffect(Unit) { reload() }
    Column(Modifier.fillMaxSize()) {
        val list = items
        val entries = list.orEmpty().map { (p, isDir, _) -> Entry(path = p, name = p.substringAfterLast('/'), isDir = isDir, size = -1, modTime = "") }
        if (sel.active) SelectionBar(sel, entries, onChanged = { scope.launch { reload() } })
        else XzTopBar(title, onBack = { nav.popBackStack() })
        when {
            list == null && error != null -> ErrorBox(error!!) { scope.launch { reload() } }
            list == null -> Loading()
            list.isEmpty() -> ErrorBox("Nothing here yet.")
            else -> LazyColumn(Modifier.fillMaxSize()) {
                itemsIndexed(list, key = { _, it -> it.first }) { i, (_, _, meta) ->
                    val e = entries[i]
                    SelectableRow(e, sel, meta = meta) { nav.open(e) }
                }
            }
        }
    }
}

@Composable
fun FavoritesScreen(nav: NavHostController) {
    val app = LocalApp.current
    PathList("Favorites", nav) { app.api.favorites().map { Triple(it.path, it.isDir, crumb(parentOf(it.path))) } }
}

@Composable
fun RecentScreen(nav: NavHostController) {
    val app = LocalApp.current
    PathList("Recent", nav) {
        app.api.recent().distinctBy { it.path }.map {
            val what = if (it.action == "uploaded") "Uploaded" else "Opened"
            Triple(it.path, false, "$what ${formatDate(it.at)} · ${crumb(parentOf(it.path))}")
        }
    }
}
