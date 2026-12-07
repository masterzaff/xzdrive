package app.xzdrive.data

import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.content.pm.ServiceInfo
import androidx.core.app.NotificationCompat
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.ForegroundInfo
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import app.xzdrive.R
import app.xzdrive.api
import app.xzdrive.offline
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.io.File
import java.io.IOException
import java.util.UUID
import java.util.concurrent.TimeUnit

/** A file or folder kept on this phone. */
@Serializable
data class OfflinePin(
    val path: String,
    val isDir: Boolean,
    val at: Long = System.currentTimeMillis(),
    /** Why the last sync couldn't refresh it, if it couldn't. */
    val error: String? = null,
)

/** A downloaded copy. [local] is relative to the offline folder. */
@Serializable
data class OfflineFile(
    val path: String,
    val name: String,
    val size: Long,
    val version: String,
    val encrypted: Boolean = false,
    val modTime: String = "",
    val local: String,
    /** The pin it's kept for. */
    val pin: String,
) {
    fun entry() = Entry(path = path, name = name, isDir = false, size = size, modTime = modTime, encrypted = encrypted, version = version)
}

@Serializable
data class OfflineSettings(
    val wifiOnly: Boolean = true,
    val everyHours: Int = 6,
    /** 0: no limit. */
    val limitBytes: Long = 0,
)

@Serializable
data class OfflineState(
    val settings: OfflineSettings = OfflineSettings(),
    val pins: List<OfflinePin> = emptyList(),
    val files: Map<String, OfflineFile> = emptyMap(),
    val lastSync: Long = 0,
    val lastError: String? = null,
    /** Files left out because of the space limit. */
    val skipped: Int = 0,
    val syncing: Boolean = false,
) {
    val used get() = files.values.sumOf { it.size }
}

private fun Entry.versionKey() = version ?: "$size:$modTime"

/**
 * Files and folders kept on this phone, in app-private storage (other apps
 * can't see them; encrypted files are stored decrypted here, like any
 * download). Read-only copies: a sync re-checks each pin against the server
 * by file version and fetches what changed; nothing is sent back.
 */
class Offline(private val context: Context) {
    val root = File(context.filesDir, "offline").apply { mkdirs() }
    private val file = File(root, "state.json")
    private val json = Json { ignoreUnknownKeys = true; encodeDefaults = true }
    private val lock = Mutex()

    private val _state = MutableStateFlow(
        runCatching { json.decodeFromString<OfflineState>(file.readText()) }.getOrDefault(OfflineState()).copy(syncing = false),
    )
    val state: StateFlow<OfflineState> = _state

    suspend fun change(block: (OfflineState) -> OfflineState) = lock.withLock {
        _state.value = block(_state.value)
        withContext(Dispatchers.IO) {
            val tmp = File(file.path + ".tmp")
            tmp.writeText(json.encodeToString(_state.value))
            tmp.renameTo(file)
        }
    }

    /** The local copy of [path], if there is one. */
    fun copyOf(path: String): File? = _state.value.files[path]?.let { File(root, it.local) }?.takeIf { it.exists() }

    fun isPinned(path: String) = _state.value.pins.any { it.path == path }

    suspend fun pin(e: Entry) {
        change { s -> if (s.pins.any { it.path == e.path }) s else s.copy(pins = s.pins + OfflinePin(e.path, e.isDir)) }
        schedule(context)
        syncNow(context)
    }

    suspend fun unpin(path: String) {
        change { s -> s.copy(pins = s.pins.filter { it.path != path }) }
        prune()
        schedule(context)
    }

    /** Signing out: every copy goes (encrypted files are stored decrypted here). */
    suspend fun clearAll() {
        WorkManager.getInstance(context).cancelUniqueWork("offline-now")
        change { it.copy(pins = emptyList(), lastError = null, skipped = 0) }
        prune { false }
        withContext(Dispatchers.IO) { File(root, "files").deleteRecursively() }
        schedule(context)
    }

    suspend fun settings(block: (OfflineSettings) -> OfflineSettings) {
        change { it.copy(settings = block(it.settings)) }
        schedule(context)
    }

    /** Deletes copies no pin wants any more. */
    suspend fun prune(keep: (OfflineFile) -> Boolean = { f -> _state.value.pins.any { it.path == f.pin } }) {
        val gone = mutableListOf<OfflineFile>()
        change { s ->
            val (stay, drop) = s.files.values.partition(keep)
            gone += drop
            s.copy(files = stay.associateBy { it.path })
        }
        withContext(Dispatchers.IO) { gone.forEach { File(root, it.local).parentFile?.deleteRecursively() } }
    }

    /** Downloads one file into place; the old copy (if any) goes once the new one is there. */
    suspend fun fetch(e: Entry, pin: String) {
        val api = context.api
        val dir = "files/" + UUID.randomUUID()
        val dest = File(File(root, dir), e.name)
        api.download(api.link(e.path), dest)
        val old = _state.value.files[e.path]
        change { s ->
            s.copy(files = s.files + (e.path to OfflineFile(e.path, e.name, e.size, e.versionKey(), e.encrypted, e.modTime, "$dir/${e.name}", pin)))
        }
        old?.let { withContext(Dispatchers.IO) { File(root, it.local).parentFile?.deleteRecursively() } }
    }

    companion object {
        private const val PERIODIC = "offline-periodic"
        private const val NOW = "offline-now"

        private fun constraints(s: OfflineSettings) = Constraints.Builder()
            .setRequiredNetworkType(if (s.wifiOnly) NetworkType.UNMETERED else NetworkType.CONNECTED)
            .setRequiresStorageNotLow(true)
            .build()

        fun schedule(context: Context) {
            val wm = WorkManager.getInstance(context)
            val s = context.offline.state.value
            if (s.pins.isEmpty()) {
                wm.cancelUniqueWork(PERIODIC)
                return
            }
            wm.enqueueUniquePeriodicWork(
                PERIODIC, ExistingPeriodicWorkPolicy.UPDATE,
                PeriodicWorkRequestBuilder<OfflineWorker>(s.settings.everyHours.toLong().coerceAtLeast(1), TimeUnit.HOURS)
                    .setConstraints(constraints(s.settings)).build(),
            )
        }

        fun syncNow(context: Context) {
            val s = context.offline.state.value
            WorkManager.getInstance(context).enqueueUniqueWork(
                NOW, ExistingWorkPolicy.APPEND_OR_REPLACE,
                OneTimeWorkRequestBuilder<OfflineWorker>().setConstraints(constraints(s.settings)).build(),
            )
        }
    }
}

/** Brings the offline copies up to date with the server. */
class OfflineWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    private val store = context.offline
    private val api = context.api

    override suspend fun doWork(): Result {
        if (api.server == null) api.load()
        if (api.server == null) return Result.success()
        store.change { it.copy(syncing = true) }
        runCatching { setForeground(foreground()) }
        return try {
            sync()
            Result.success()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            store.change { it.copy(lastError = e.friendly()) }
            if (e is IOException && !(e is ApiException && e.status < 500)) Result.retry() else Result.success()
        } finally {
            withContext(NonCancellable) { store.change { it.copy(syncing = false) } }
        }
    }

    private suspend fun sync() {
        val s0 = store.state.value
        val wanted = linkedMapOf<String, Pair<Entry, String>>() // path → entry, pin
        val reached = mutableSetOf<String>() // pins whose server side was read in full
        for (p in s0.pins) {
            try {
                val files = if (p.isDir) walk(p.path) else listOf(api.stat(p.path))
                files.forEach { e -> wanted.putIfAbsent(e.path, e to p.path) }
                reached += p.path
                store.change { s -> s.copy(pins = s.pins.map { if (it.path == p.path) it.copy(error = null) else it }) }
            } catch (e: ApiException) {
                if (e.status >= 500 || e.status == 429) throw e
                // Gone or moved on the server: the pin stays, with why; its copies are kept for now.
                store.change { s -> s.copy(pins = s.pins.map { if (it.path == p.path) it.copy(error = e.friendly()) else it }) }
            }
        }
        // Copies no longer on the server under a pin that was read in full, or of removed pins.
        val pins = s0.pins.map { it.path }.toSet()
        store.prune { f -> f.pin in pins && (f.pin !in reached || f.path in wanted) }

        val limit = s0.settings.limitBytes
        var used = 0L
        var skipped = 0
        var waiting: String? = null
        for ((e, pin) in wanted.values) {
            if (isStopped) return
            val have = store.state.value.files[e.path]
            if (limit > 0 && used + e.size > limit) {
                skipped++
                continue
            }
            used += e.size
            if (have != null && have.version == e.versionKey() && store.copyOf(e.path) != null) continue
            try {
                store.fetch(e, pin)
            } catch (x: ApiException) {
                if (x.locked) {
                    waiting = "Encrypted files wait for encryption to be unlocked"
                    continue
                }
                if (x.status >= 500 || x.status == 429) throw x
                waiting = "${e.name}: ${x.friendly()}"
            }
        }
        // Over the limit: copies that no longer fit are dropped, newest pins keep less.
        if (limit > 0) {
            var total = 0L
            val fits = wanted.keys.filter { p ->
                val f = store.state.value.files[p] ?: return@filter false
                if (total + f.size > limit) false else { total += f.size; true }
            }.toSet()
            store.prune { it.path in fits || it.pin !in reached }
        }
        store.change { it.copy(lastSync = System.currentTimeMillis(), lastError = waiting, skipped = skipped) }
    }

    /** Every file under a folder. */
    private suspend fun walk(dir: String): List<Entry> {
        val out = mutableListOf<Entry>()
        val todo = ArrayDeque(listOf(dir))
        while (todo.isNotEmpty()) {
            val d = todo.removeFirst()
            for (e in api.list(d).entries) {
                if (e.isDir) todo += e.path else out += e
            }
        }
        return out
    }

    private fun foreground(): ForegroundInfo {
        val nm = applicationContext.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Offline files", NotificationManager.IMPORTANCE_MIN))
        val n = NotificationCompat.Builder(applicationContext, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_upload)
            .setContentTitle("Updating offline files")
            .setOngoing(true)
            .setSilent(true)
            .build()
        return ForegroundInfo(NOTE, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
    }

    companion object {
        private const val CHANNEL = "offline"
        private const val NOTE = 1101
    }
}
