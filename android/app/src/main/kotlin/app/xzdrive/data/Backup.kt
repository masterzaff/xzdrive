package app.xzdrive.data

import android.content.ContentUris
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.BatteryManager
import android.provider.DocumentsContract
import android.provider.MediaStore
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import androidx.work.workDataOf
import app.xzdrive.api
import app.xzdrive.backups
import app.xzdrive.uploads
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.io.File
import java.time.Instant
import java.util.UUID
import java.util.concurrent.TimeUnit

/** One backup: a folder on this phone → a folder on the server. */
@Serializable
data class BackupFolder(
    val id: String = UUID.randomUUID().toString(),
    /** What the person sees, e.g. "DCIM/Camera". */
    val label: String,
    /** A media folder: MediaStore's relative path with a trailing slash, e.g. "DCIM/Camera/". */
    val mediaPath: String? = null,
    /** Any other folder: a tree picked with the system folder picker (a kept grant). */
    val treeUri: String? = null,
    /** Server folder, e.g. "/drv/Backups/Phone/Camera"; created on the first upload. */
    val target: String,
    val lastScan: Long = 0,
    val lastError: String? = null,
)

@Serializable
data class BackupSettings(
    val enabled: Boolean = true,
    val wifiOnly: Boolean = true,
    val charging: Boolean = false,
    val videos: Boolean = true,
    val folders: List<BackupFolder> = emptyList(),
)

/** A file in a backed-up phone folder. */
data class LocalFile(
    /** Stable per folder: the MediaStore id or the document id. */
    val key: String,
    val uri: Uri,
    val name: String,
    /** Subfolder inside the backed-up folder ("" or "a/b"). */
    val sub: String,
    val size: Long,
    val modified: Long,
) {
    /** Changes when the file does: a new or edited file is sent again. */
    val stamp get() = "$size:$modified"
}

/** A media folder on this phone, for picking. */
data class MediaFolder(val path: String, val count: Int)

/**
 * Folder backups: the settings and, per folder, a ledger of the files
 * already on the server (key → size:modified), so each scan only sends what
 * is new or changed. Deleting on the phone never deletes on the server.
 */
class Backups(private val context: Context) {
    private val dir = File(context.filesDir, "backup").apply { mkdirs() }
    private val file = File(dir, "settings.json")
    private val json = Json { ignoreUnknownKeys = true; encodeDefaults = true }
    private val lock = Mutex()

    private val _settings = MutableStateFlow(load())
    val settings: StateFlow<BackupSettings> = _settings

    private fun load(): BackupSettings =
        runCatching { json.decodeFromString<BackupSettings>(file.readText()) }.getOrDefault(BackupSettings())

    private fun write(file: File, text: String) {
        val tmp = File(file.path + ".tmp")
        tmp.writeText(text)
        tmp.renameTo(file)
    }

    suspend fun change(block: (BackupSettings) -> BackupSettings) {
        lock.withLock {
            _settings.value = block(_settings.value)
            withContext(Dispatchers.IO) { write(file, json.encodeToString(_settings.value)) }
        }
        schedule(context)
    }

    suspend fun updateFolder(id: String, block: (BackupFolder) -> BackupFolder) =
        change { s -> s.copy(folders = s.folders.map { if (it.id == id) block(it) else it }) }

    suspend fun remove(id: String) {
        val f = _settings.value.folders.firstOrNull { it.id == id }
        change { s -> s.copy(folders = s.folders.filter { it.id != id }) }
        ledgerFile(id).delete()
        f?.treeUri?.let { u ->
            runCatching { context.contentResolver.releasePersistableUriPermission(Uri.parse(u), Intent.FLAG_GRANT_READ_URI_PERMISSION) }
        }
    }

    // --- ledgers ---

    private val ledgers = mutableMapOf<String, MutableMap<String, String>>()
    private fun ledgerFile(id: String) = File(dir, "ledger-$id.json")

    private fun ledgerLocked(id: String): MutableMap<String, String> = ledgers.getOrPut(id) {
        runCatching { json.decodeFromString<Map<String, String>>(ledgerFile(id).readText()) }.getOrDefault(emptyMap()).toMutableMap()
    }

    suspend fun ledger(id: String): Map<String, String> = lock.withLock { HashMap(ledgerLocked(id)) }

    /** Remembers files as being on the server. */
    suspend fun record(id: String, entries: Map<String, String>) {
        if (entries.isEmpty()) return
        lock.withLock {
            if (_settings.value.folders.none { it.id == id }) return // removed meanwhile
            val l = ledgerLocked(id)
            l.putAll(entries)
            withContext(Dispatchers.IO) { write(ledgerFile(id), json.encodeToString(l.toMap())) }
        }
    }

    // --- reading the phone ---

    /** Files in a backed-up folder, subfolders included. */
    fun scan(f: BackupFolder, videos: Boolean): List<LocalFile> = when {
        f.mediaPath != null -> scanMedia(f.mediaPath, videos)
        f.treeUri != null -> scanTree(Uri.parse(f.treeUri), videos)
        else -> emptyList()
    }

    private fun scanMedia(prefix: String, videos: Boolean): List<LocalFile> {
        val out = mutableListOf<LocalFile>()
        val cols = arrayOf(
            MediaStore.MediaColumns._ID, MediaStore.MediaColumns.DISPLAY_NAME, MediaStore.MediaColumns.SIZE,
            MediaStore.MediaColumns.DATE_MODIFIED, MediaStore.MediaColumns.RELATIVE_PATH,
        )
        val kinds = buildList {
            add(MediaStore.Images.Media.EXTERNAL_CONTENT_URI)
            if (videos) add(MediaStore.Video.Media.EXTERNAL_CONTENT_URI)
        }
        for (base in kinds) {
            val c = context.contentResolver.query(
                base, cols,
                "${MediaStore.MediaColumns.RELATIVE_PATH} LIKE ? ESCAPE '\\' AND ${MediaStore.MediaColumns.IS_PENDING} = 0",
                arrayOf(likePrefix(prefix)), null,
            ) ?: continue
            c.use {
                while (it.moveToNext()) {
                    val id = it.getLong(0)
                    val name = it.getString(1) ?: continue
                    val rel = it.getString(4) ?: continue
                    if (!rel.startsWith(prefix)) continue // LIKE ignores case
                    out += LocalFile(
                        key = (if (base == MediaStore.Images.Media.EXTERNAL_CONTENT_URI) "i" else "v") + id,
                        uri = ContentUris.withAppendedId(base, id),
                        name = name.replace('/', '_'),
                        sub = rel.removePrefix(prefix).trim('/'),
                        size = it.getLong(2),
                        modified = it.getLong(3),
                    )
                }
            }
        }
        return out
    }

    private fun scanTree(tree: Uri, videos: Boolean): List<LocalFile> {
        val out = mutableListOf<LocalFile>()
        val cols = arrayOf(
            DocumentsContract.Document.COLUMN_DOCUMENT_ID, DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE, DocumentsContract.Document.COLUMN_SIZE,
            DocumentsContract.Document.COLUMN_LAST_MODIFIED,
        )
        val todo = ArrayDeque(listOf(DocumentsContract.getTreeDocumentId(tree) to ""))
        while (todo.isNotEmpty()) {
            val (doc, sub) = todo.removeFirst()
            val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, doc)
            val c = context.contentResolver.query(children, cols, null, null, null) ?: continue
            c.use {
                while (it.moveToNext()) {
                    val id = it.getString(0) ?: continue
                    val name = it.getString(1) ?: continue
                    val mime = it.getString(2) ?: ""
                    if (mime == DocumentsContract.Document.MIME_TYPE_DIR) {
                        if (!name.startsWith(".")) todo += id to (if (sub.isEmpty()) name else "$sub/$name")
                        continue
                    }
                    if (name.startsWith(".") || (!videos && mime.startsWith("video/"))) continue
                    out += LocalFile(
                        key = "d$id",
                        uri = DocumentsContract.buildDocumentUriUsingTree(tree, id),
                        name = name.replace('/', '_'),
                        sub = sub,
                        size = if (it.isNull(3)) -1 else it.getLong(3),
                        modified = if (it.isNull(4)) 0 else it.getLong(4),
                    )
                }
            }
        }
        return out.filter { it.size >= 0 }
    }

    /** Media folders on this phone with how many photos and videos each holds. */
    fun mediaFolders(videos: Boolean): List<MediaFolder> {
        val counts = mutableMapOf<String, Int>()
        val kinds = buildList {
            add(MediaStore.Images.Media.EXTERNAL_CONTENT_URI)
            if (videos) add(MediaStore.Video.Media.EXTERNAL_CONTENT_URI)
        }
        for (base in kinds) {
            context.contentResolver.query(base, arrayOf(MediaStore.MediaColumns.RELATIVE_PATH), null, null, null)?.use {
                while (it.moveToNext()) {
                    val rel = it.getString(0) ?: continue
                    counts[rel] = (counts[rel] ?: 0) + 1
                }
            }
        }
        return counts.map { (p, n) -> MediaFolder(p, n) }.sortedWith(
            compareByDescending<MediaFolder> { it.path.startsWith("DCIM/") }.thenBy(String.CASE_INSENSITIVE_ORDER) { it.path },
        )
    }

    companion object {
        /** Backup uploads queued at once; the next batch follows when they're done. */
        const val BATCH = 100

        private const val PERIODIC = "backup-periodic"
        private const val TRIGGER = "backup-trigger"
        private const val NOW = "backup-now"

        private fun likePrefix(p: String) = p.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_") + "%"

        /** Where a phone file goes on the server. */
        fun targetPath(f: BackupFolder, l: LocalFile): String {
            val d = if (l.sub.isEmpty()) f.target else f.target.trimEnd('/') + "/" + l.sub
            return join(d, l.name)
        }

        private fun constraints(s: BackupSettings, content: Boolean = false) = Constraints.Builder()
            .setRequiredNetworkType(if (s.wifiOnly) NetworkType.UNMETERED else NetworkType.CONNECTED)
            .setRequiresCharging(s.charging)
            .apply {
                if (content) {
                    addContentUriTrigger(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, true)
                    if (s.videos) addContentUriTrigger(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, true)
                    setTriggerContentUpdateDelay(30, TimeUnit.SECONDS)
                    setTriggerContentMaxDelay(10, TimeUnit.MINUTES)
                }
            }
            .build()

        /** Sets up (or cancels) the hourly check and the "new photo" trigger to match the settings. */
        fun schedule(context: Context) {
            val wm = WorkManager.getInstance(context)
            val s = context.backups.settings.value
            if (!s.enabled || s.folders.isEmpty()) {
                wm.cancelUniqueWork(PERIODIC)
                wm.cancelUniqueWork(TRIGGER)
                return
            }
            wm.enqueueUniquePeriodicWork(
                PERIODIC, ExistingPeriodicWorkPolicy.UPDATE,
                PeriodicWorkRequestBuilder<BackupWorker>(1, TimeUnit.HOURS).setConstraints(constraints(s)).build(),
            )
            if (s.folders.any { it.mediaPath != null }) armTrigger(context, ExistingWorkPolicy.REPLACE) else wm.cancelUniqueWork(TRIGGER)
        }

        /** A content trigger fires once; each run sets up the next. */
        internal fun armTrigger(context: Context, policy: ExistingWorkPolicy) {
            val s = context.backups.settings.value
            val req = OneTimeWorkRequestBuilder<BackupWorker>()
                .setConstraints(constraints(s, content = true))
                .setInputData(workDataOf(BackupWorker.TRIGGERED to true))
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(TRIGGER, policy, req)
        }

        /** Checks the folders now (still waiting for Wi-Fi or charging when those are set). */
        fun runNow(context: Context) {
            val s = context.backups.settings.value
            WorkManager.getInstance(context).enqueueUniqueWork(
                NOW, ExistingWorkPolicy.KEEP,
                OneTimeWorkRequestBuilder<BackupWorker>().setConstraints(constraints(s)).build(),
            )
        }

        /** Whether backup uploads may go now (Wi-Fi only, charging only). */
        fun allowedNow(context: Context): Boolean {
            val s = context.backups.settings.value
            if (!s.enabled) return false
            if (s.wifiOnly) {
                val cm = context.getSystemService(ConnectivityManager::class.java)
                val caps = cm.getNetworkCapabilities(cm.activeNetwork) ?: return false
                if (!caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)) return false
            }
            if (s.charging && !context.getSystemService(BatteryManager::class.java).isCharging) return false
            return true
        }
    }
}

/**
 * Looks through the backed-up folders and queues what the server doesn't
 * have yet, a batch at a time, through the normal upload queue.
 */
class BackupWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    private val store = context.backups
    private val queue = context.uploads
    private val api = context.api

    override suspend fun doWork(): Result {
        try {
            if (api.server == null) api.load()
            val s = store.settings.value
            if (!s.enabled || api.server == null) return Result.success()
            var room = Backups.BATCH - queue.all.value.count { it.backupOf != null && it.active }
            for (f in s.folders) {
                if (room <= 0) break
                try {
                    room -= check(f, s.videos, room)
                    store.updateFolder(f.id) { it.copy(lastScan = System.currentTimeMillis(), lastError = null) }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    store.updateFolder(f.id) { it.copy(lastScan = System.currentTimeMillis(), lastError = e.friendly()) }
                }
            }
        } finally {
            if (inputData.getBoolean(TRIGGERED, false) && store.settings.value.folders.any { it.mediaPath != null }) {
                Backups.armTrigger(applicationContext, ExistingWorkPolicy.APPEND_OR_REPLACE)
            }
        }
        return Result.success()
    }

    /** Queues up to [room] new or changed files of one folder; returns how many. */
    private suspend fun check(f: BackupFolder, videos: Boolean, room: Int): Int {
        val files = withContext(Dispatchers.IO) { store.scan(f, videos) }
        val ledger = store.ledger(f.id)
        val inQueue = queue.all.value.filter { it.backupOf == f.id }.associateBy { it.backupKey }
        // Skip what's already queued (or waiting for unlock); a finished item may be sent again once the file changed.
        val todo = files.filter { l ->
            ledger[l.key] != l.stamp && inQueue[l.key]?.let { it.finished } != false
        }.sortedBy { it.modified } // oldest first, so an interrupted first backup fills in order
        if (todo.isEmpty()) return 0

        // Already on the server with the same size (a reinstall, a cleared ledger): just note it.
        val there = mutableMapOf<String, Map<String, Long>>()
        val known = mutableMapOf<String, String>()
        val send = mutableListOf<Pair<LocalFile, String>>()
        for (l in todo) {
            if (send.size >= room) break
            val dest = Backups.targetPath(f, l)
            val dir = parentOf(dest)
            val names = there.getOrPut(dir) {
                try {
                    api.list(dir).entries.filter { !it.isDir }.associate { it.name to it.size }
                } catch (e: ApiException) {
                    if (e.status == 404) emptyMap() else throw e
                }
            }
            if (names[l.name] == l.size) known[l.key] = l.stamp else send += l to dest
        }
        store.record(f.id, known)
        queue.removeFailedBackups(f.id, send.map { it.first.key }.toSet())
        queue.addBackups(f.id, send)
        return send.size
    }

    companion object {
        const val TRIGGERED = "triggered"
    }
}

/** When a backup file's upload finished: the ledger notes it. */
suspend fun Context.backupDone(u: Upload) {
    val id = u.backupOf ?: return
    val key = u.backupKey ?: return
    val stamp = u.backupStamp ?: return
    backups.record(id, mapOf(key to stamp))
}

fun modTimeOf(l: LocalFile): String? =
    l.modified.takeIf { it > 0 }?.let {
        // MediaStore gives seconds, documents milliseconds.
        Instant.ofEpochMilli(if (it < 100_000_000_000L) it * 1000 else it).toString()
    }
