package app.xzdrive.ui

import android.net.Uri
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.SwapVert
import androidx.compose.material.icons.outlined.Tune
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.layout.Column
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarHostState
import androidx.navigation.NavHostController
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument
import app.xzdrive.api
import app.xzdrive.uploads
import app.xzdrive.data.Api
import app.xzdrive.data.ApiException
import app.xzdrive.data.Entry
import app.xzdrive.data.Status
import app.xzdrive.data.friendly
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** App-wide state: the server's status and the unlock prompt. */
class AppState(val api: Api) {
    var status by mutableStateOf<Status?>(null)
    var askUnlock by mutableStateOf(false)

    /** For work that must outlive the screen or bar that started it (bulk actions, Undo). */
    val bg = kotlinx.coroutines.MainScope()

    suspend fun refreshStatus() {
        runCatching { api.status() }.onSuccess { status = it }
    }

    /** Runs a call; a "locked" error opens the unlock prompt instead of failing loudly. */
    suspend fun <T> guard(block: suspend () -> T): Result<T> = runCatching { block() }.onFailure {
        if (it is ApiException && it.locked) askUnlock = true
    }
}

val LocalApp = staticCompositionLocalOf<AppState> { error("no AppState") }

object Routes {
    const val HOME = "home"
    const val FOLDER = "folder?path={path}"
    const val PREVIEW = "preview?path={path}"
    const val SEARCH = "search"
    const val FAVORITES = "favorites"
    const val RECENT = "recent"
    const val TRASH = "trash"
    const val BACKUP = "backup"
    const val OFFLINE = "offline"
    const val ACTIVITY = "activity"
    const val SETTINGS = "settings"

    fun folder(path: String) = "folder?path=" + Uri.encode(path)
    fun preview(path: String) = "preview?path=" + Uri.encode(path)
}

fun NavHostController.open(path: String, isDir: Boolean) = navigate(if (isDir) Routes.folder(path) else Routes.preview(path))
fun NavHostController.open(e: Entry) = open(e.path, e.isDir)

private data class Tab(val route: String, val label: String, val icon: ImageVector)

private val tabs = listOf(
    Tab(Routes.HOME, "Files", Icons.Outlined.Folder),
    Tab(Routes.ACTIVITY, "Activity", Icons.Outlined.SwapVert),
    Tab(Routes.SETTINGS, "Settings", Icons.Outlined.Tune),
)

@Composable
fun XzNav() {
    val api = LocalContext.current.api
    val signedIn by api.signedIn.collectAsState()
    when (signedIn) {
        null -> Loading()
        false -> SignInScreen()
        true -> Main(api)
    }
}

@Composable
private fun Main(api: Api) {
    val app = remember { AppState(api) }
    val snack = remember { SnackbarHostState() }
    val nav = rememberNavController()
    val entry by nav.currentBackStackEntryAsState()
    val route = entry?.destination?.route

    LaunchedEffect(Unit) {
        while (true) {
            app.refreshStatus()
            delay(30_000)
        }
    }
    // From the upload notification.
    LaunchedEffect(Inbox.showActivity) {
        if (Inbox.showActivity) {
            Inbox.showActivity = false
            nav.navigate(Routes.ACTIVITY) {
                popUpTo(Routes.HOME) { saveState = true }
                launchSingleTop = true
            }
        }
    }
    // Shared files: go where a folder can be picked.
    val sharing = Inbox.shared.isNotEmpty()
    LaunchedEffect(sharing) {
        if (sharing && route != Routes.HOME && route != Routes.FOLDER) nav.popBackStack(Routes.HOME, inclusive = false)
    }
    // Unlocked from anywhere (here or the web app): uploads waiting for it continue.
    val ctx = LocalContext.current
    LaunchedEffect(app.status?.locked) {
        if (app.status?.locked == false) ctx.uploads.resumeWaiting()
    }

    CompositionLocalProvider(LocalApp provides app, LocalSnack provides snack, LocalUnlocked provides (app.status?.locked == false)) {
        Scaffold(
            snackbarHost = { SnackbarHost(snack) },
            bottomBar = {
                if (route != Routes.PREVIEW && route != Routes.SEARCH) {
                    NavigationBar {
                        val group = when (route) {
                            Routes.ACTIVITY -> Routes.ACTIVITY
                            Routes.SETTINGS -> Routes.SETTINGS
                            else -> Routes.HOME
                        }
                        tabs.forEach { t ->
                            NavigationBarItem(
                                selected = group == t.route,
                                onClick = {
                                    if (group == t.route && t.route == Routes.HOME) {
                                        nav.popBackStack(Routes.HOME, inclusive = false)
                                    } else {
                                        nav.navigate(t.route) {
                                            popUpTo(Routes.HOME) { saveState = true }
                                            launchSingleTop = true
                                            restoreState = true
                                        }
                                    }
                                },
                                icon = { Icon(t.icon, null) },
                                label = { Text(t.label) },
                            )
                        }
                    }
                }
            },
        ) { pad ->
            val pathArg = listOf(navArgument("path") { type = NavType.StringType; defaultValue = "/" })
            NavHost(nav, startDestination = Routes.HOME, modifier = Modifier.padding(pad)) {
                composable(Routes.HOME) { HomeScreen(nav) }
                composable(Routes.FOLDER, arguments = pathArg) { FolderScreen(it.arguments?.getString("path") ?: "/", nav) }
                composable(Routes.PREVIEW, arguments = pathArg) { PreviewScreen(it.arguments?.getString("path") ?: "/", nav) }
                composable(Routes.SEARCH) { SearchScreen(nav) }
                composable(Routes.FAVORITES) { FavoritesScreen(nav) }
                composable(Routes.RECENT) { RecentScreen(nav) }
                composable(Routes.TRASH) { TrashScreen(nav) }
                composable(Routes.BACKUP) { BackupScreen(nav) }
                composable(Routes.OFFLINE) { OfflineScreen(nav) }
                composable(Routes.ACTIVITY) { ActivityScreen() }
                composable(Routes.SETTINGS) { SettingsScreen(nav) }
            }
        }
        if (app.askUnlock) UnlockDialog(onDone = { app.askUnlock = false })
    }
}

@Composable
fun UnlockDialog(onDone: () -> Unit) {
    val app = LocalApp.current
    val scope = rememberCoroutineScope()
    var pass by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var err by remember { mutableStateOf<String?>(null) }
    AlertDialog(
        onDismissRequest = { if (!busy) onDone() },
        title = { Text("Unlock encryption") },
        text = {
            Column {
                Text(
                    "Encrypted files need the server unlocked. This unlocks it for everyone until it restarts or you lock it.",
                    style = MaterialTheme.typography.bodyMedium,
                )
                OutlinedTextField(
                    value = pass,
                    onValueChange = { pass = it; err = null },
                    label = { Text("Encryption passphrase") },
                    singleLine = true,
                    visualTransformation = PasswordVisualTransformation(),
                    isError = err != null,
                    supportingText = err?.let { { Text(it) } },
                    modifier = Modifier.padding(top = 12.dp),
                )
            }
        },
        confirmButton = {
            TextButton(enabled = pass.isNotEmpty() && !busy, onClick = {
                busy = true
                scope.launch {
                    runCatching { app.api.unlock(pass) }
                        .onSuccess {
                            app.refreshStatus()
                            onDone()
                        }
                        .onFailure { err = if (it is ApiException && it.unauthorized) "Wrong passphrase" else it.friendly() }
                    busy = false
                }
            }) { Text("Unlock") }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = onDone) { Text("Later") } },
    )
}
