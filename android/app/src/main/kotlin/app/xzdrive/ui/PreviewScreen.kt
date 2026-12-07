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
    val listing = ListCache.map[dir]
    val current = listing?.firstOrNull { it.path == path }

    Box(Modifier.fillMaxSize().background(Color.Black)) {
        when {
            error != null -> ErrorBox(error!!)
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

@Composable
private fun rememberLink(e: Entry): String? {
    val app = LocalApp.current
    val link by produceState<String?>(null, e.path, e.version) {
        value = app.guard { app.api.link(e.path) }.getOrNull()
    }
    return link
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
        if (link == null) {
            CircularProgressIndicator(color = White)
        } else {
            AsyncImage(
                model = link,
                contentDescription = e.name,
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
    val player = remember { ExoPlayer.Builder(ctx).build() }
    DisposableEffect(Unit) { onDispose { player.release() } }
    LaunchedEffect(link) {
        if (link != null) {
            player.setMediaItem(MediaItem.fromUri(link))
            player.prepare()
            player.playWhenReady = true
        }
    }
    AndroidView(
        factory = { PlayerView(it).apply { this.player = player } },
        modifier = Modifier.fillMaxSize().padding(top = 56.dp),
    )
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
