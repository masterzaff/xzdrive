package app.xzdrive.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.media3.common.MediaItem
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.ui.PlayerView
import androidx.navigation.NavHostController
import app.xzdrive.data.Entry
import app.xzdrive.data.friendly
import app.xzdrive.data.parentOf
import coil3.compose.AsyncImage
import app.xzdrive.api
import app.xzdrive.offline
import android.net.Uri
import coil3.compose.AsyncImagePainter
import androidx.media3.common.Player
import androidx.media3.common.PlaybackException
import androidx.compose.material.icons.outlined.ErrorOutline
import androidx.compose.material.icons.outlined.BrokenImage
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.draw.blur
import kotlinx.coroutines.launch

private val White = Color(0xFFF2F2F2)
private val Dim = Color(0xFFA1A1A1)

@Composable
fun PreviewScreen(path: String, nav: NavHostController) {
    val app = LocalApp.current
    val dir = parentOf(path)
    var error by remember { mutableStateOf<String?>(null) }

    // Siblings come from the folder's listing, so photos can be swiped through.
    LaunchedEffect(dir) {
        if (ListCache.map[dir] == null) {
            app.guard { app.api.list(dir) }
                .onSuccess { ListCache.map[dir] = it.entries }
                .onFailure { error = it.friendly() }
        }
    }
    // Without the server, the folder's offline copies stand in for its listing.
    val ctx = LocalContext.current
    val kept = remember(dir) { ctx.offline.state.value.files.values.filter { parentOf(it.path) == dir }.map { it.entry() } }
    val listing = ListCache.map[dir] ?: kept.takeIf { error != null && it.isNotEmpty() }
    val current = listing?.firstOrNull { it.path == path }

    Box(Modifier.fillMaxSize().background(Color.Black)) {
        when {
            listing == null && error != null -> ErrorBox(error!!)
            listing == null -> Loading()
            current == null -> ErrorBox("This file isn't there any more.")
            current.kind == Kind.Image -> {
                val images = sorted(listing, Sort.Name).filter { it.kind == Kind.Image }
                Gallery(images, images.indexOf(current).coerceAtLeast(0), nav)
            }
            current.kind == Kind.Video || current.kind == Kind.Audio -> {
                Player(current)
                Bar(current, null, nav)
            }
            else -> {
                Other(current)
                Bar(current, null, nav)
            }
        }
    }
}

@Composable
private fun Bar(e: Entry, position: String?, nav: NavHostController) {
    var sheet by remember { mutableStateOf(false) }
    var fetch by remember { mutableStateOf<Hand?>(null) }
    Row(
        Modifier.fillMaxWidth().background(Color.Black.copy(alpha = 0.55f)).padding(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = { nav.popBackStack() }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, "Back", tint = White) }
        Column(Modifier.weight(1f)) {
            Text(e.name, color = White, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.titleMedium)
            Text(listOfNotNull(position, formatSize(e.size), if (e.encrypted) "Encrypted" else null).joinToString(" · "),
                color = Dim, style = MaterialTheme.typography.bodySmall)
        }
        IconButton(onClick = { fetch = Hand.Share }) { Icon(Icons.Outlined.Share, "Share", tint = White) }
        IconButton(onClick = { sheet = true }) { Icon(Icons.Outlined.MoreVert, "More", tint = White) }
    }
    fetch?.let { FetchDialog(e, it) { fetch = null } }
    if (sheet) ItemSheet(e, nav, onDismiss = { sheet = false }, onChanged = {
        // Renamed, trashed or converted: the listing changed, go back to it.
        ListCache.map.remove(parentOf(e.path))
        nav.popBackStack()
    })
}

/** A file's signed URL: null while it's made, then the URL or why it failed. */
@Composable
private fun rememberLink(e: Entry): Result<String>? {
    val app = LocalApp.current
    val unlocked = LocalUnlocked.current // a file that needed unlocking is tried again once it is
    val ctx = LocalContext.current
    val link by produceState<Result<String>?>(null, e.path, e.version, unlocked) {
        // A copy kept on the phone opens without the server.
        val copy = ctx.offline.copyOf(e.path)
        value = if (copy != null) Result.success(Uri.fromFile(copy).toString()) else app.guard { app.api.link(e.path) }
    }
    return link
}

/** Asks the server why a file didn't load, for the broken state. */
@Composable
private fun rememberWhy(link: String?, failed: Boolean): String? {
    val app = LocalApp.current
    val why by produceState<String?>(null, link, failed) {
        value = if (failed && link != null && !link.startsWith("file:")) app.api.probe(link) else null
    }
    return why
}

/** The small list thumbnail (usually cached already), blurred, behind a spinner. */
@Composable
private fun Placeholder(e: Entry) {
    val ctx = LocalContext.current
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        if (e.hasThumb && (!e.encrypted || LocalUnlocked.current)) {
            AsyncImage(
                model = ctx.api.thumbUrl(e),
                contentDescription = null,
                contentScale = ContentScale.Fit,
                modifier = Modifier.fillMaxSize().blur(12.dp).graphicsLayer { alpha = 0.7f },
            )
        } else {
            Icon(e.kind.icon(), null, tint = Dim.copy(alpha = 0.5f), modifier = Modifier.size(96.dp))
        }
        CircularProgressIndicator(color = White, modifier = Modifier.size(36.dp), strokeWidth = 3.dp)
    }
}

/** A file that couldn't be shown: a broken-image card with the reason. */
@Composable
private fun Broken(e: Entry, why: String?) {
    Column(
        Modifier.fillMaxSize().padding(32.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Icon(
            if (e.kind == Kind.Image) Icons.Outlined.BrokenImage else Icons.Outlined.ErrorOutline,
            null, tint = Dim, modifier = Modifier.size(72.dp),
        )
        Spacer(Modifier.height(16.dp))
        Text(if (e.kind == Kind.Image) "Couldn't show this image" else "Couldn't play this file", color = White, style = MaterialTheme.typography.titleMedium)
        Spacer(Modifier.height(6.dp))
        Text(
            why ?: if (e.encrypted) "It may be damaged, or encrypted with a key this server doesn't have." else "It may be damaged or in a format this phone can't open.",
            color = Dim, style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center,
        )
    }
}

@Composable
private fun Gallery(images: List<Entry>, start: Int, nav: NavHostController) {
    val pager = rememberPagerState(initialPage = start) { images.size }
    var zoomed by remember { mutableStateOf(false) }
    Box(Modifier.fillMaxSize()) {
        HorizontalPager(pager, userScrollEnabled = !zoomed, beyondViewportPageCount = 1, modifier = Modifier.fillMaxSize()) { i ->
            ZoomImage(images[i], onZoom = { if (i == pager.currentPage) zoomed = it })
        }
        val e = images[pager.currentPage]
        Bar(e, "${pager.currentPage + 1} of ${images.size}", nav)
    }
}

@Composable
private fun ZoomImage(e: Entry, onZoom: (Boolean) -> Unit) {
    val link = rememberLink(e)
    var scale by remember { mutableFloatStateOf(1f) }
    var offset by remember { mutableStateOf(Offset.Zero) }
    val state = rememberTransformableState { zoom, pan, _ ->
        scale = (scale * zoom).coerceIn(1f, 6f)
        offset = if (scale > 1f) offset + pan else Offset.Zero
        onZoom(scale > 1f)
    }
    var img by remember(link) { mutableStateOf<AsyncImagePainter.State>(AsyncImagePainter.State.Empty) }
    val url = link?.getOrNull()
    val failed = link?.isFailure == true || img is AsyncImagePainter.State.Error
    val why = link?.exceptionOrNull()?.friendly() ?: rememberWhy(url, failed)
    Box(
        Modifier
            .fillMaxSize()
            .pointerInput(Unit) {
                detectTapGestures(onDoubleTap = {
                    if (scale > 1f) {
                        scale = 1f
                        offset = Offset.Zero
                    } else {
                        scale = 2.5f
                    }
                    onZoom(scale > 1f)
                })
            }
            .transformable(state, canPan = { scale > 1f }),
        contentAlignment = Alignment.Center,
    ) {
        if (failed) {
            Broken(e, why)
        } else {
            if (img !is AsyncImagePainter.State.Success) Placeholder(e)
            if (url != null) AsyncImage(
                model = url,
                contentDescription = e.name,
                onState = { img = it },
                modifier = Modifier.fillMaxSize().graphicsLayer {
                    scaleX = scale
                    scaleY = scale
                    translationX = offset.x
                    translationY = offset.y
                },
            )
        }
    }
}

@Composable
private fun Player(e: Entry) {
    val ctx = LocalContext.current
    val link = rememberLink(e)
    val url = link?.getOrNull()
    var ready by remember { mutableStateOf(false) }
    var playError by remember { mutableStateOf(false) }
    val player = remember { ExoPlayer.Builder(ctx).build() }
    DisposableEffect(Unit) {
        val l = object : Player.Listener {
            override fun onPlaybackStateChanged(state: Int) {
                if (state == Player.STATE_READY) ready = true
            }
            override fun onPlayerError(error: PlaybackException) {
                playError = true
            }
        }
        player.addListener(l)
        onDispose {
            player.removeListener(l)
            player.release()
        }
    }
    LaunchedEffect(url) {
        if (url != null) {
            player.setMediaItem(MediaItem.fromUri(url))
            player.prepare()
            player.playWhenReady = true
        }
    }
    val failed = link?.isFailure == true || playError
    val why = link?.exceptionOrNull()?.friendly() ?: rememberWhy(url, failed)
    Box(Modifier.fillMaxSize().padding(top = 56.dp)) {
        when {
            failed -> Broken(e, why)
            else -> {
                AndroidView(
                    factory = { PlayerView(it).apply { this.player = player } },
                    modifier = Modifier.fillMaxSize(),
                )
                if (!ready) Placeholder(e)
            }
        }
    }
}

@Composable
private fun Other(e: Entry) {
    val ctx = LocalContext.current
    val app = LocalApp.current
    val snack = LocalSnack.current
    val scope = rememberCoroutineScope()
    var fetch by remember { mutableStateOf<Hand?>(null) }
    Column(
        Modifier.fillMaxSize().padding(32.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Icon(e.kind.icon(), null, tint = Dim, modifier = Modifier.size(72.dp))
        Spacer(Modifier.height(16.dp))
        Text(e.name, color = White, style = MaterialTheme.typography.titleMedium)
        Text(formatSize(e.size), color = Dim, style = MaterialTheme.typography.bodySmall)
        Spacer(Modifier.height(24.dp))
        Button(onClick = { fetch = Hand.OpenWith }) {
            Icon(Icons.AutoMirrored.Outlined.OpenInNew, null, Modifier.size(18.dp))
            Spacer(Modifier.size(8.dp))
            Text("Open with…")
        }
        Spacer(Modifier.height(8.dp))
        OutlinedButton(onClick = {
            scope.launch {
                app.guard { saveToPhone(ctx, app.api.link(e.path, download = true), e.name) }
                    .onSuccess { snack.showSnackbar("Saving to Downloads") }
                    .onFailure { snack.showSnackbar(it.friendly()) }
            }
        }) {
            Icon(Icons.Outlined.Download, null, Modifier.size(18.dp), tint = White)
            Spacer(Modifier.size(8.dp))
            Text("Save to phone", color = White)
        }
    }
    fetch?.let { FetchDialog(e, it) { fetch = null } }
}
