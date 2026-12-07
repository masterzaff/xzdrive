package app.xzdrive.data

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.OpenableColumns
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.io.File
import java.io.IOException
import java.time.Instant
import java.util.UUID

/** A file picked on the phone, before it is queued. */
data class Picked(val uri: Uri, val name: String, val size: Long, val modTime: String?)

@Serializable
data class Upload(
    val id: String,
    val uri: String,
    val name: String,
    val path: String,
    val size: Long,
    val modTime: String? = null,
    /** null: the folder's setting. */
    val encrypt: Boolean? = null,
    /** The file is the app's own copy, deleted once it's no longer needed. */
    val temp: Boolean = false,
    /** A persisted read grant, released once it's no longer needed. */
    val granted: Boolean = false,
    val sessionId: String? = null,
    val state: State = State.Queued,
    val sent: Long = 0,
    val error: String? = null,
    val encrypted: Boolean? = null,
    val at: Long = System.currentTimeMillis(),
    /** Set for folder backups: which backup, the phone file's key and its size:modified when queued. */
    val backupOf: String? = null,
    val backupKey: String? = null,
    val backupStamp: String? = null,
) {
    @Serializable
    enum class State { Queued, Uploading, Finalizing, Waiting, Done, Failed }

    val dir get() = parentOf(path)
    val active get() = state == State.Queued || state == State.Uploading || state == State.Finalizing
    val finished get() = state == State.Done || state == State.Failed
}

/**
 * This phone's uploads: a queue saved to disk, worked through by
 * [UploadWorker] in the background. The server keeps each upload's bytes,
 * so an interrupted one continues where it stopped.
 */
class Uploads(private val context: Context) {
    private val file = File(context.filesDir, "uploads.json")
    private val json = Json { ignoreUnknownKeys = true; encodeDefaults = true }
    private val lock = Mutex()
    private val io = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    private val _items = MutableStateFlow<List<Upload>>(emptyList())
    val all: StateFlow<List<Upload>> = _items

    init {
        _items.value = runCatching { json.decodeFromString<List<Upload>>(file.readText()) }.getOrDefault(emptyList())
    }

    private fun save() {
        val snapshot = _items.value
        runCatching {
            val tmp = File(file.path + ".tmp")
            tmp.writeText(json.encodeToString(snapshot))
            tmp.renameTo(file)
        }
    }

    fun get(id: String) = _items.value.firstOrNull { it.id == id }

    /** Changes an item; [persist] false for progress, which is fetched from the server anyway. */
    suspend fun update(id: String, persist: Boolean = true, change: (Upload) -> Upload) = lock.withLock {
        _items.value = _items.value.map { if (it.id == id) change(it) else it }
        if (persist) save()
    }

    /** Queues picked files, each to its full destination path, and starts the worker. */
    suspend fun add(files: List<Pair<Picked, String>>, encrypt: Boolean?) {
        val new = withContext(Dispatchers.IO) {
            files.map { (p, dest) ->
                val (uri, temp, granted) = keepReadable(p.uri, p.name, p.size < 0)
                val size = if (p.size >= 0) p.size else File(uri.path!!).length()
                Upload(
                    id = UUID.randomUUID().toString(),
                    uri = uri.toString(),
                    name = dest.substringAfterLast('/'),
                    path = dest,
                    size = size,
                    modTime = p.modTime,
                    encrypt = encrypt,
                    temp = temp,
                    granted = granted,
                )
            }
        }
        lock.withLock {
            _items.value = _items.value + new
            save()
        }
        UploadWorker.start(context)
    }

    /**
     * Uploads may run after the app is closed, so the file must stay
     * readable: keep the picker's grant, or copy it (a shared file's grant
     * ends with the activity). A file of unknown size is copied to learn it.
     */
    private fun keepReadable(uri: Uri, name: String, mustCopy: Boolean): Triple<Uri, Boolean, Boolean> {
        if (uri.scheme == "file") return Triple(uri, true, false)
        if (!mustCopy) {
            try {
                context.contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
                return Triple(uri, false, true)
            } catch (_: SecurityException) {
            }
        }
        val dest = File(File(File(context.filesDir, "outbox"), UUID.randomUUID().toString()), name)
        dest.parentFile!!.mkdirs()
        val input = context.contentResolver.openInputStream(uri) ?: throw IOException("Can't read $name")
        input.use { i -> dest.outputStream().use { o -> i.copyTo(o, 256 * 1024) } }
        return Triple(Uri.fromFile(dest), true, false)
    }

    /** Lets go of an item's local file: its copy or its read grant. */
    fun release(u: Upload) {
        val uri = Uri.parse(u.uri)
        if (u.temp && uri.scheme == "file") {
            uri.path?.let { File(it).parentFile?.deleteRecursively() }
        }
        if (u.granted) {
            runCatching { context.contentResolver.releasePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
        }
    }

    /** Items the worker should pick up; ones it was running when the app died count too. */
    fun pending(): List<Upload> = _items.value.filter { it.active }

    /**
     * Queues backup files. They're read in place (media access or the
     * folder's kept grant), never copied; the server folder's policy decides
     * encryption, and an existing file of that name is replaced.
     */
    suspend fun addBackups(folder: String, files: List<Pair<LocalFile, String>>) {
        if (files.isEmpty()) return
        val new = files.map { (l, dest) ->
            Upload(
                id = UUID.randomUUID().toString(),
                uri = l.uri.toString(),
                name = dest.substringAfterLast('/'),
                path = dest,
                size = l.size,
                modTime = modTimeOf(l),
                backupOf = folder,
                backupKey = l.key,
                backupStamp = l.stamp,
            )
        }
        lock.withLock {
            _items.value = _items.value + new
            save()
        }
        UploadWorker.start(context)
    }

    /** Finished backup items (failed, or done before the file changed) about to be queued again. */
    suspend fun removeFailedBackups(folder: String, keys: Set<String>) {
        remove(_items.value.filter { it.backupOf == folder && it.backupKey in keys && it.finished }.map { it.id })
    }

    fun retry(id: String) {
        io.launch {
            update(id) { it.copy(state = Upload.State.Queued, error = null) }
            UploadWorker.start(context)
        }
    }

    /** Uploads waiting for encryption to be unlocked continue. */
    fun resumeWaiting() {
        io.launch {
            lock.withLock {
                _items.value = _items.value.map { if (it.state == Upload.State.Waiting) it.copy(state = Upload.State.Queued, error = null) else it }
                save()
            }
            if (pending().isNotEmpty()) UploadWorker.start(context)
        }
    }

    fun cancel(id: String, api: Api) {
        io.launch {
            val u = get(id) ?: return@launch
            remove(listOf(id))
            u.sessionId?.let { s -> if (!u.finished) runCatching { api.cancelUpload(s) } }
        }
    }

    fun clearFinished() {
        io.launch { remove(_items.value.filter { it.finished || it.state == Upload.State.Waiting }.map { it.id }) }
    }

    private suspend fun remove(ids: List<String>) {
        val gone = lock.withLock {
            val (out, keep) = _items.value.partition { it.id in ids }
            _items.value = keep
            save()
            out
        }
        gone.forEach { release(it) }
    }

    /** Old finished uploads are forgotten, so the list stays short. */
    suspend fun trim(keep: Int = 50) {
        val done = _items.value.filter { it.state == Upload.State.Done }.sortedByDescending { it.at }
        if (done.size > keep) remove(done.drop(keep).map { it.id })
    }

    companion object {
        /** Name, size and modified time of a picked file. */
        fun describe(context: Context, uri: Uri): Picked? {
            if (uri.scheme == "file") {
                val f = File(uri.path ?: return null)
                return Picked(uri, f.name, f.length(), Instant.ofEpochMilli(f.lastModified()).toString())
            }
            val cols = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE, DocumentsContract.Document.COLUMN_LAST_MODIFIED)
            val c = runCatching { context.contentResolver.query(uri, cols, null, null, null) }.getOrNull()
                ?: runCatching { context.contentResolver.query(uri, cols.copyOf(2), null, null, null) }.getOrNull()
                ?: return null
            c.use {
                if (!it.moveToFirst()) return null
                val name = it.getString(0)?.takeIf { n -> n.isNotBlank() } ?: uri.lastPathSegment ?: "file"
                val size = if (it.isNull(1)) -1 else it.getLong(1)
                val mod = if (it.columnCount > 2 && !it.isNull(2)) it.getLong(2).takeIf { m -> m > 0 } else null
                return Picked(uri, name.replace('/', '_'), size, mod?.let { m -> Instant.ofEpochMilli(m).toString() })
            }
        }
    }
}
