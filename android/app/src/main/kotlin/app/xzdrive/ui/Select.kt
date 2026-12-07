package app.xzdrive.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.DriveFileMove
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.LockOpen
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.SelectAll
import androidx.compose.material.icons.outlined.Star
import androidx.compose.material.icons.outlined.StarBorder
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarResult
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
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
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.xzdrive.data.Entry
import app.xzdrive.data.Transfer
import app.xzdrive.data.friendly
import app.xzdrive.data.join
import app.xzdrive.data.parentOf
import kotlinx.coroutines.launch

/** The items picked with long-press on one screen, by path. */
class Selection {
    val map = mutableStateMapOf<String, Entry>()
    val active get() = map.isNotEmpty()
    val items get() = map.values.toList()
    fun has(e: Entry) = e.path in map
    fun clear() = map.clear()
    fun toggle(e: Entry) {
        if (map.remove(e.path) == null) map[e.path] = e
    }
}

/** A row in a list that can select: long-press starts, taps then add or remove. */
@Composable
fun SelectableRow(
    e: Entry,
    sel: Selection,
    meta: String = entryMeta(e),
    onMore: (() -> Unit)? = null,
    onOpen: () -> Unit,
) {
    EntryRow(
        e, meta,
        onClick = { if (sel.active) sel.toggle(e) else onOpen() },
        onMore = onMore,
        selected = if (sel.active) sel.has(e) else null,
        onLongClick = { sel.toggle(e) },
    )
}

/** Items waiting for the folder to move or copy them into. */
object Moving {
    var items by mutableStateOf<List<Entry>>(emptyList())
    var copy by mutableStateOf(false)
    fun clear() {
        items = emptyList()
    }
}

fun count(n: Int, what: String = "item") = if (n == 1) "1 $what" else "$n ${what}s"

private fun driveOf(path: String) = path.trim('/').substringBefore('/')

/** The top bar while items are selected, with what can be done to them. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SelectionBar(sel: Selection, all: List<Entry>, onChanged: () -> Unit) {
    val app = LocalApp.current
    val snack = LocalSnack.current
    val ctx = LocalContext.current
    var menu by remember { mutableStateOf(false) }
    var trashing by remember { mutableStateOf<List<Entry>?>(null) }
    var starred by remember { mutableStateOf<Set<String>?>(null) }
    BackHandler { sel.clear() }
    LaunchedEffect(Unit) { starred = runCatching { app.api.favorites().map { it.path }.toSet() }.getOrNull() }

    val items = sel.items
    val files = items.filter { !it.isDir }
    val locked = app.status?.locked == true
    val allStarred = starred?.let { s -> items.all { it.path in s } }

    /** One call per item; a summary at the end. */
    fun each(list: List<Entry>, done: (Int) -> String, block: suspend (Entry) -> Unit) {
        sel.clear() // this bar goes away with it, so the work runs in the app's scope
        app.bg.launch {
            var failed = 0
            var why: String? = null
            for (e in list) {
                app.guard { block(e) }.onFailure { failed++; if (why == null) why = it.friendly() }
            }
            val ok = list.size - failed
            snack.showSnackbar(if (failed == 0) done(ok) else "${done(ok)}. $failed failed: $why")
            onChanged()
        }
    }

    /** One background job for them all. */
    fun job(done: String, block: suspend () -> Unit) {
        sel.clear()
        app.bg.launch {
            app.guard { block() }
                .onSuccess { snack.showSnackbar(done) }
                .onFailure { snack.showSnackbar(it.friendly()) }
        }
    }

    fun pick(copy: Boolean) {
        menu = false
        Moving.items = items
        Moving.copy = copy
        sel.clear()
    }

    TopAppBar(
        windowInsets = WindowInsets(0, 0, 0, 0),
        navigationIcon = { IconButton(onClick = { sel.clear() }) { Icon(Icons.Outlined.Close, "Done") } },
        title = { Text("${items.size} selected") },
        actions = {
            if (items.size < all.distinctBy { it.path }.size) {
                IconButton(onClick = { all.forEach { sel.map[it.path] = it } }) { Icon(Icons.Outlined.SelectAll, "Select all") }
            }
            IconButton(onClick = { trashing = items }) { Icon(Icons.Outlined.Delete, "Move to trash") }
            IconButton(onClick = { menu = true }) { Icon(Icons.Outlined.MoreVert, "More") }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                MenuRow("Move to…", Icons.AutoMirrored.Outlined.DriveFileMove) { pick(copy = false) }
                MenuRow("Copy to…", Icons.Outlined.ContentCopy) { pick(copy = true) }
                if (files.isNotEmpty()) {
                    MenuRow(if (files.size == items.size) "Save to phone" else "Save ${count(files.size, "file")} to phone", Icons.Outlined.Download) {
                        menu = false
                        each(files, { "Saving ${count(it, "file")} to Downloads" }) { e ->
                            saveToPhone(ctx, app.api.link(e.path, download = true), e.name)
                        }
                    }
                }
                when (allStarred) {
                    true -> MenuRow("Remove from favorites", Icons.Outlined.Star) {
                        menu = false
                        each(items, { "Removed ${count(it)} from favorites" }) { app.api.removeFavorite(it.path) }
                    }
                    false -> MenuRow("Add to favorites", Icons.Outlined.StarBorder) {
                        menu = false
                        val add = items.filter { it.path !in starred.orEmpty() }
                        each(add, { "Added ${count(it)} to favorites" }) { app.api.addFavorite(it.path) }
                    }
                    null -> {}
                }
                // Folders also get the setting for new uploads, like the single-folder action.
                val folders = items.any { it.isDir }
                MenuRow("Encrypt", Icons.Outlined.Lock, enabled = !locked) {
                    menu = false
                    job("Encrypting in the background. See Activity.") { app.api.convertMany(items.map { it.path }, true, folders) }
                }
                MenuRow("Remove encryption", Icons.Outlined.LockOpen, enabled = !locked) {
                    menu = false
                    job("Decrypting in the background. See Activity.") { app.api.convertMany(items.map { it.path }, false, folders) }
                }
            }
        },
    )

    trashing?.let { list ->
        AlertDialog(
            onDismissRequest = { trashing = null },
            title = { Text(if (list.size == 1) "Move “${list[0].name}” to trash?" else "Move ${count(list.size)} to trash?") },
            text = { Text("They can be restored from Trash for 30 days.") },
            confirmButton = {
                TextButton(onClick = {
                    trashing = null
                    sel.clear()
                    trashWithUndo(app, snack, list, onChanged)
                }) { Text("Move to trash", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { trashing = null }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun MenuRow(label: String, icon: ImageVector, enabled: Boolean = true, onClick: () -> Unit) {
    DropdownMenuItem(text = { Text(label) }, leadingIcon = { Icon(icon, null) }, enabled = enabled, onClick = onClick)
}

/** What a move or copy into one folder will do, before asking about name clashes. */
private class MovePlan(
    val items: List<Entry>,
    val dest: String,
    val copy: Boolean,
    val crossDrive: Boolean,
    /** Names already in the folder → whether each is a folder. */
    val there: Map<String, Boolean>,
) {
    val clashes = items.filter { it.name in there && parentOf(it.path) != dest }

    /**
     * Each item's new path. Copying into an item's own folder always makes a
     * "name (1)" copy; only like replaces like (a file a file, a folder,
     * merged, a folder); two items with one name never land on each other.
     */
    fun pairs(how: Clash): List<Transfer> {
        val used = mutableSetOf<String>()
        val out = mutableListOf<Transfer>()
        for (e in items) {
            var name = e.name
            var replace = false
            if (name in there) {
                val self = parentOf(e.path) == dest
                when {
                    self -> name = uniqueName(name, there.keys + used)
                    how == Clash.Skip -> continue
                    how == Clash.Replace && there[name] == e.isDir -> replace = true
                    else -> name = uniqueName(name, there.keys + used)
                }
            }
            if (!replace && name in used) name = uniqueName(name, there.keys + used)
            used += name
            out += Transfer(e.path, join(dest, name), replace)
        }
        return out
    }
}

private class Refused(message: String) : Exception(message)

private suspend fun planMove(app: AppState, items: List<Entry>, dest: String, copy: Boolean): MovePlan {
    val verb = if (copy) "copied" else "moved"
    val list = items.distinctBy { it.path }.filter { copy || parentOf(it.path) != dest }
    if (list.isEmpty()) throw Refused("They're already in this folder.")
    if (list.any { it.path.trim('/').count { c -> c == '/' } == 0 }) throw Refused("Drives themselves can't be $verb.")
    if (list.any { dest == it.path || dest.startsWith(it.path + "/") }) throw Refused("A folder can't be $verb into itself.")
    val there = app.api.list(dest).entries.associate { it.name to it.isDir }
    return MovePlan(list, dest, copy, list.any { driveOf(it.path) != driveOf(dest) }, there)
}

/**
 * Shown while items picked with "Move to…" or "Copy to…" wait for a folder.
 * [dir] is the open folder (null on the drives list); [onMoved] reloads it.
 */
@Composable
fun MoveBar(dir: String?, onMoved: () -> Unit = {}) {
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var ask by remember { mutableStateOf<MovePlan?>(null) }
    val n = Moving.items.size
    if (n == 0) return
    val copy = Moving.copy
    val verb = if (copy) "Copy" else "Move"

    fun run(plan: MovePlan, how: Clash) {
        val pairs = plan.pairs(how)
        Moving.clear()
        if (pairs.isEmpty()) return
        busy = true
        app.bg.launch {
            // Copies, other drives and replacing run as a job; a plain move within a drive is a rename.
            if (plan.copy || plan.crossDrive || pairs.any { it.replace }) {
                app.guard { app.api.transfer(!plan.copy, pairs) }
                    .onSuccess { snack.showSnackbar("${if (plan.copy) "Copying" else "Moving"} ${count(pairs.size)} in the background. See Activity.") }
                    .onFailure { snack.showSnackbar(it.friendly()) }
                busy = false
                return@launch
            }
            val done = mutableListOf<Transfer>()
            for (t in pairs) {
                val r = app.guard { app.api.move(t.from, t.to) }
                if (r.isFailure) {
                    snack.showSnackbar("Couldn't move “${t.from.substringAfterLast('/')}”: ${r.exceptionOrNull()!!.friendly()}")
                    break
                }
                done += t
            }
            done.forEach { ListCache.map.remove(parentOf(it.from)) }
            busy = false
            onMoved()
            if (done.isEmpty()) return@launch
            val where = plan.dest.substringAfterLast('/')
            val msg = if (done.size == 1) "Moved “${done[0].from.substringAfterLast('/')}” to $where" else "Moved ${count(done.size)} to $where"
            if (snack.showSnackbar(msg, actionLabel = "Undo", duration = SnackbarDuration.Long) == SnackbarResult.ActionPerformed) {
                for (t in done.asReversed()) {
                    app.guard { app.api.move(t.to, t.from) }.onFailure { snack.showSnackbar(it.friendly()); return@launch }
                }
                done.forEach { ListCache.map.remove(parentOf(it.from)) }
                onMoved()
            }
        }
    }

    Surface(color = MaterialTheme.colorScheme.secondaryContainer) {
        Row(
            Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Text("${if (copy) "Copying" else "Moving"} ${count(n)}", style = MaterialTheme.typography.titleSmall)
                Text(
                    if (dir == null) "Open the folder to ${verb.lowercase()} into" else "to ${crumb(dir)}",
                    style = MaterialTheme.typography.bodySmall,
                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            }
            TextButton(onClick = { Moving.clear() }) { Text("Cancel") }
            if (dir != null) {
                Button(enabled = !busy, onClick = {
                    busy = true
                    scope.launch {
                        app.guard { planMove(app, Moving.items, dir, copy) }
                            .onSuccess { if (it.clashes.isEmpty()) run(it, Clash.KeepBoth) else ask = it }
                            .onFailure { snack.showSnackbar(it.friendly()) }
                        busy = false
                    }
                }) { Text("$verb here") }
            }
        }
    }

    ask?.let { plan ->
        val clashes = plan.clashes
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
                                        Clash.KeepBoth -> "${verb} as “${uniqueName(clashes[0].name, plan.there.keys)}”"
                                        Clash.Replace -> "Overwrite files; merge folders into folders"
                                        Clash.Skip -> if (clashes.size == plan.items.size) "${verb} nothing" else "${verb} only the rest"
                                    },
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { ask = null; run(plan, how) }) { Text(verb) } },
            dismissButton = { TextButton(onClick = { ask = null }) { Text("Cancel") } },
        )
    }
}
