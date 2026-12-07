package app.xzdrive.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.outlined.AudioFile
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.OfflinePin
import androidx.compose.runtime.collectAsState
import app.xzdrive.offline
import androidx.compose.material.icons.outlined.Movie
import androidx.compose.material.icons.outlined.PictureAsPdf
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.xzdrive.api
import app.xzdrive.data.Entry
import coil3.compose.AsyncImage
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

/** Snackbar host shared by all screens. */
val LocalSnack = staticCompositionLocalOf { SnackbarHostState() }

/** Whether the server's encryption is unlocked (thumbnails of encrypted files need it). */
val LocalUnlocked = staticCompositionLocalOf { false }

enum class Kind { Folder, Image, Video, Audio, Pdf, Other }

private val imageExt = setOf("jpg", "jpeg", "png", "gif", "webp", "heic", "heif", "bmp", "avif")
private val thumbExt = setOf("jpg", "jpeg", "png", "gif", "webp") // what the server can preview
private val videoExt = setOf("mp4", "m4v", "mkv", "webm", "mov", "3gp")
private val audioExt = setOf("mp3", "m4a", "aac", "flac", "ogg", "opus", "wav")

fun ext(name: String) = name.substringAfterLast('.', "").lowercase(Locale.ROOT)

fun kindOf(name: String, isDir: Boolean): Kind = when {
    isDir -> Kind.Folder
    ext(name) in imageExt -> Kind.Image
    ext(name) in videoExt -> Kind.Video
    ext(name) in audioExt -> Kind.Audio
    ext(name) == "pdf" -> Kind.Pdf
    else -> Kind.Other
}

val Entry.kind get() = kindOf(name, isDir)
val Entry.hasThumb get() = !isDir && ext(name) in thumbExt

fun Kind.icon(): ImageVector = when (this) {
    Kind.Folder -> Icons.Outlined.Folder
    Kind.Image -> Icons.Outlined.Image
    Kind.Video -> Icons.Outlined.Movie
    Kind.Audio -> Icons.Outlined.AudioFile
    Kind.Pdf -> Icons.Outlined.PictureAsPdf
    Kind.Other -> Icons.Outlined.Description
}

fun formatSize(b: Long): String {
    if (b < 0) return ""
    if (b < 1024) return "$b B"
    val units = listOf("KB", "MB", "GB", "TB")
    var v = b / 1024.0
    var i = 0
    while (v >= 1024 && i < units.size - 1) {
        v /= 1024
        i++
    }
    return if (v >= 100) "%.0f %s".format(v, units[i]) else "%.1f %s".format(v, units[i])
}

private val dayMonth = DateTimeFormatter.ofPattern("d MMM", Locale.getDefault())
private val dayMonthYear = DateTimeFormatter.ofPattern("d MMM yyyy", Locale.getDefault())
private val clock = DateTimeFormatter.ofPattern("HH:mm", Locale.getDefault())

/** "14:05" today, "3 Mar" this year, "3 Mar 2024" before. */
fun formatDate(iso: String): String {
    val t = runCatching { Instant.parse(iso).atZone(ZoneId.systemDefault()) }.getOrNull() ?: return ""
    val today = LocalDate.now()
    return when {
        t.toLocalDate() == today -> t.format(clock)
        t.year == today.year -> t.format(dayMonth)
        else -> t.format(dayMonthYear)
    }
}

/** "gdrive › Photos 2024" for a path's folder. */
fun crumb(path: String): String = path.trim('/').split('/').filter { it.isNotEmpty() }.joinToString(" › ")

@Composable
fun Thumb(e: Entry, size: Int = 40) {
    val shape = RoundedCornerShape(10.dp)
    Box(
        Modifier.size(size.dp).clip(shape).background(MaterialTheme.colorScheme.surfaceVariant),
        contentAlignment = Alignment.Center,
    ) {
        Icon(e.kind.icon(), null, tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size((size * 0.55).dp))
        if (e.hasThumb && (!e.encrypted || LocalUnlocked.current)) {
            val ctx = LocalContext.current
            AsyncImage(
                model = ctx.api.thumbUrl(e),
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
        }
    }
}

/**
 * One file or folder. [selected] is null outside selection mode; in it the
 * row shows a check instead of the ⋮ button. Long-press selects when
 * [onLongClick] is given, else it opens [onMore].
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun EntryRow(
    e: Entry,
    meta: String = entryMeta(e),
    onClick: () -> Unit,
    onMore: (() -> Unit)? = null,
    selected: Boolean? = null,
    onLongClick: (() -> Unit)? = onMore,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .then(if (selected == true) Modifier.background(MaterialTheme.colorScheme.secondaryContainer) else Modifier)
            .combinedClickable(onClick = onClick, onLongClick = onLongClick)
            .heightIn(min = 60.dp)
            .padding(start = 16.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (selected == true) {
            Box(Modifier.size(40.dp), contentAlignment = Alignment.Center) {
                Icon(Icons.Filled.CheckCircle, "Selected", tint = MaterialTheme.colorScheme.primary, modifier = Modifier.size(30.dp))
            }
        } else {
            Thumb(e)
        }
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(e.name, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge, modifier = Modifier.weight(1f, fill = false))
                if (e.encrypted) {
                    Spacer(Modifier.width(4.dp))
                    Icon(Icons.Outlined.Lock, "Encrypted", tint = encColor, modifier = Modifier.size(14.dp))
                }
                val kept = LocalContext.current.offline.state.collectAsState().value
                if (e.path in kept.files || kept.pins.any { it.path == e.path }) {
                    Spacer(Modifier.width(4.dp))
                    Icon(Icons.Outlined.OfflinePin, "Available offline", tint = MaterialTheme.colorScheme.primary, modifier = Modifier.size(14.dp))
                }
            }
            Text(meta, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (onMore != null && selected == null) {
            IconButton(onClick = onMore) { Icon(Icons.Outlined.MoreVert, "More") }
        } else {
            Spacer(Modifier.width(12.dp))
        }
    }
}

fun entryMeta(e: Entry): String {
    val base = if (e.isDir) "Folder · ${formatDate(e.modTime)}" else "${formatSize(e.size)} · ${formatDate(e.modTime)}"
    // Fix these from the web app, which can rename or merge them.
    return if (e.duplicate) "$base · Same name as another" else base
}

@Composable
fun Loading() {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
}

@Composable
fun ErrorBox(message: String, onRetry: (() -> Unit)? = null) {
    Column(
        Modifier.fillMaxSize().padding(32.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(message, textAlign = TextAlign.Center, color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (onRetry != null) TextButton(onClick = onRetry) { Text("Try again") }
    }
}

@Composable
fun SectionLabel(text: String) {
    Text(
        text.uppercase(),
        style = MaterialTheme.typography.labelSmall.copy(letterSpacing = 0.8.sp),
        color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(start = 16.dp, top = 18.dp, bottom = 6.dp),
    )
}
