package app.xzdrive.data

import android.content.Context
import android.content.res.AssetFileDescriptor
import android.database.Cursor
import android.database.MatrixCursor
import android.graphics.Point
import android.net.Uri
import android.os.CancellationSignal
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.DocumentsContract.Root
import android.provider.DocumentsProvider
import app.xzdrive.R
import app.xzdrive.XzApp
import app.xzdrive.ui.mimeOf
import app.xzdrive.ui.uniqueName
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import java.io.File
import java.io.FileNotFoundException
import java.time.Instant
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/**
 * Shows xzdrive in Android's file picker ("Open from", "Save to"), so other
 * apps can open, save, create, rename and delete files on the server.
 * Document IDs are server paths; "/" is the list of drives.
 *
 * Opening a file downloads it to this app's cache first (or uses its
 * offline copy), since most apps need to seek. Writing goes to a local file
 * that is uploaded through the normal upload queue when the app closes it.
 */
class DocsProvider : DocumentsProvider() {
    private val known = ConcurrentHashMap<String, Entry>()
    /** Files created here whose content hasn't reached the server yet. */
    private val pending = ConcurrentHashMap<String, Entry>()
    private lateinit var handler: Handler

    // Providers start before Application.onCreate, so everything app-wide is looked up lazily.
    private val app get() = context!!.applicationContext as XzApp
    private val api get() = app.api

    override fun onCreate(): Boolean {
        handler = Handler(HandlerThread("docs-close").apply { start() }.looper)
        return true
    }

    private fun <T> call(block: suspend () -> T): T = runBlocking {
        if (api.server == null) api.load()
        try {
            withTimeout(60_000) { block() }
        } catch (e: ApiException) {
            throw FileNotFoundException(if (e.locked) "Encrypted files are locked. Unlock them in xzdrive." else e.friendly())
        } catch (e: java.io.IOException) {
            throw FileNotFoundException(e.friendly())
        }
    }

    // --- roots ---

    override fun queryRoots(projection: Array<out String>?): Cursor {
        val c = MatrixCursor(projection ?: ROOT_COLS)
        runBlocking { if (api.server == null) api.load() }
        if (api.signedIn.value != true) return c // signed out: nothing to show
        c.newRow().apply {
            add(Root.COLUMN_ROOT_ID, ROOT)
            add(Root.COLUMN_DOCUMENT_ID, "/")
            add(Root.COLUMN_TITLE, "xzdrive")
            add(Root.COLUMN_SUMMARY, api.serverText.removePrefix("https://").removePrefix("http://"))
            add(Root.COLUMN_ICON, R.mipmap.ic_launcher)
            add(Root.COLUMN_FLAGS, Root.FLAG_SUPPORTS_CREATE or Root.FLAG_SUPPORTS_IS_CHILD or Root.FLAG_SUPPORTS_SEARCH)
        }
        return c
    }

    // --- reading the tree ---

    override fun queryDocument(documentId: String, projection: Array<out String>?): Cursor {
        val c = MatrixCursor(projection ?: DOC_COLS)
        when {
            documentId == "/" -> addDir(c, "/", "xzdrive", drive = false, root = true)
            documentId.count { it == '/' } == 1 -> addDir(c, documentId, documentId.substring(1), drive = true)
            else -> add(c, pending[documentId] ?: known[documentId] ?: call { api.stat(documentId) }.also { known[it.path] = it })
        }
        return c
    }

    override fun queryChildDocuments(parentId: String, projection: Array<out String>?, sortOrder: String?): Cursor {
        val c = MatrixCursor(projection ?: DOC_COLS)
        if (parentId == "/") {
            call { api.mounts() }.filter { it.available }.forEach { addDir(c, "/" + it.name, it.name, drive = true) }
        } else {
            val entries = call { api.list(parentId).entries }
            entries.forEach { known[it.path] = it; add(c, it) }
            // Written here and now on the server: the server's entry is the real one.
            val sending = app.uploads.all.value.filter { it.active }.map { it.path }.toSet()
            entries.forEach { if (it.path !in sending) pending.remove(it.path) }
            pending.values.filter { parentOf(it.path) == parentId && entries.none { e -> e.path == it.path } }.forEach { add(c, it) }
        }
        c.setNotificationUri(context!!.contentResolver, DocumentsContract.buildChildDocumentsUri(authority(context!!), parentId))
        return c
    }

    override fun querySearchDocuments(rootId: String, query: String, projection: Array<out String>?): Cursor {
        val c = MatrixCursor(projection ?: DOC_COLS)
        call { api.search(query) }.results.take(200).forEach { h ->
            val e = known[h.path] ?: Entry(path = h.path, name = h.name, isDir = h.isDir, size = -1, modTime = "")
            if (e.isDir) addDir(c, e.path, e.name, drive = false) else add(c, e)
        }
        return c
    }

    override fun isChildDocument(parentDocumentId: String, documentId: String): Boolean =
        parentDocumentId == "/" || documentId.startsWith(parentDocumentId.trimEnd('/') + "/")

    override fun getDocumentType(documentId: String): String {
        val e = pending[documentId] ?: known[documentId]
        return if (documentId.count { it == '/' } <= 1 || e?.isDir == true) Document.MIME_TYPE_DIR else mimeOf(documentId.substringAfterLast('/'))
    }

    private fun addDir(c: MatrixCursor, id: String, name: String, drive: Boolean, root: Boolean = false) {
        c.newRow().apply {
            add(Document.COLUMN_DOCUMENT_ID, id)
            add(Document.COLUMN_DISPLAY_NAME, name)
            add(Document.COLUMN_MIME_TYPE, Document.MIME_TYPE_DIR)
            add(Document.COLUMN_SIZE, null)
            add(Document.COLUMN_LAST_MODIFIED, known[id]?.let { millis(it.modTime) })
            add(
                Document.COLUMN_FLAGS,
                when {
                    root -> 0
                    drive -> Document.FLAG_DIR_SUPPORTS_CREATE
                    else -> Document.FLAG_DIR_SUPPORTS_CREATE or Document.FLAG_SUPPORTS_DELETE or Document.FLAG_SUPPORTS_RENAME
                },
            )
        }
    }

    private fun add(c: MatrixCursor, e: Entry) {
        if (e.isDir) return addDir(c, e.path, e.name, drive = false)
        // An encrypted file's thumbnail needs unlocking; while locked the picker falls back to an icon.
        val thumb = ext(e.name) in THUMB_EXT
        c.newRow().apply {
            add(Document.COLUMN_DOCUMENT_ID, e.path)
            add(Document.COLUMN_DISPLAY_NAME, e.name)
            add(Document.COLUMN_MIME_TYPE, mimeOf(e.name))
            add(Document.COLUMN_SIZE, e.size.takeIf { it >= 0 })
            add(Document.COLUMN_LAST_MODIFIED, millis(e.modTime))
            add(
                Document.COLUMN_FLAGS,
                Document.FLAG_SUPPORTS_WRITE or Document.FLAG_SUPPORTS_DELETE or Document.FLAG_SUPPORTS_RENAME or
                    (if (thumb) Document.FLAG_SUPPORTS_THUMBNAIL else 0),
            )
        }
    }

    // --- opening ---

    override fun openDocument(documentId: String, mode: String, signal: CancellationSignal?): ParcelFileDescriptor {
        val ctx = context!!
        val writing = 'w' in mode
        if (!writing) {
            val f = app.offline.copyOf(documentId) ?: fetch(documentId)
            return ParcelFileDescriptor.open(f, ParcelFileDescriptor.MODE_READ_ONLY)
        }
        // Writing: a local file, uploaded over the server's when closed. "rw" starts from the current content.
        val name = documentId.substringAfterLast('/')
        val dest = File(File(File(ctx.filesDir, "outbox"), UUID.randomUUID().toString()), name)
        dest.parentFile!!.mkdirs()
        if ('r' in mode && pending[documentId] == null) {
            (app.offline.copyOf(documentId) ?: fetch(documentId)).copyTo(dest, overwrite = true)
        } else {
            dest.createNewFile()
        }
        return ParcelFileDescriptor.open(dest, ParcelFileDescriptor.parseMode(mode), handler) { err ->
            if (err != null) {
                dest.parentFile?.deleteRecursively()
                return@open
            }
            runBlocking {
                app.uploads.add(listOf(Uploads.describe(ctx, Uri.fromFile(dest))!!.copy(name = name) to documentId), null)
            }
            pending[documentId] = Entry(path = documentId, name = name, isDir = false, size = dest.length(), modTime = Instant.now().toString())
            known.remove(documentId)
            notifyChanged(parentOf(documentId))
        }
    }

    /** Downloads a file to the cache; old downloads are cleared as new ones come. */
    private fun fetch(path: String): File {
        val root = File(context!!.cacheDir, "docs")
        root.listFiles()?.filter { System.currentTimeMillis() - it.lastModified() > 6 * 3600_000L }?.forEach { it.deleteRecursively() }
        val dest = File(File(root, UUID.randomUUID().toString()), path.substringAfterLast('/'))
        call { api.download(api.link(path), dest) }
        return dest
    }

    override fun openDocumentThumbnail(documentId: String, sizeHint: Point, signal: CancellationSignal?): AssetFileDescriptor {
        val e = known[documentId] ?: throw FileNotFoundException(documentId)
        val dest = File(File(context!!.cacheDir, "docthumbs"), UUID.randomUUID().toString() + ".jpg")
        call { api.download(api.thumbUrl(e, size = maxOf(sizeHint.x, sizeHint.y).coerceIn(64, 512)), dest) }
        val pfd = ParcelFileDescriptor.open(dest, ParcelFileDescriptor.MODE_READ_ONLY)
        dest.delete() // the open descriptor keeps it readable
        return AssetFileDescriptor(pfd, 0, AssetFileDescriptor.UNKNOWN_LENGTH)
    }

    // --- changing ---

    override fun createDocument(parentDocumentId: String, mimeType: String, displayName: String): String {
        if (parentDocumentId == "/") throw FileNotFoundException("Pick a drive first")
        val clean = displayName.replace('/', '_').trim().ifEmpty { "Untitled" }
        val taken = call { api.list(parentDocumentId).entries.map { it.name }.toSet() } + pending.values.filter { parentOf(it.path) == parentDocumentId }.map { it.name }
        val name = uniqueName(clean, taken)
        val path = join(parentDocumentId, name)
        if (mimeType == Document.MIME_TYPE_DIR) {
            call { api.mkdir(path) }
        } else {
            // It appears on the server once the app writes and closes it.
            pending[path] = Entry(path = path, name = name, isDir = false, size = 0, modTime = Instant.now().toString())
        }
        notifyChanged(parentDocumentId)
        return path
    }

    override fun renameDocument(documentId: String, displayName: String): String {
        val to = join(parentOf(documentId), displayName.replace('/', '_'))
        call { api.move(documentId, to) }
        known.remove(documentId)
        notifyChanged(parentOf(documentId))
        return to
    }

    override fun deleteDocument(documentId: String) {
        if (pending.remove(documentId) == null) call { api.trash(documentId) }
        known.remove(documentId)
        notifyChanged(parentOf(documentId))
    }

    private fun notifyChanged(dir: String) {
        val ctx = context ?: return
        ctx.contentResolver.notifyChange(DocumentsContract.buildChildDocumentsUri(authority(ctx), dir), null)
    }

    companion object {
        private const val ROOT = "xzdrive"
        private val THUMB_EXT = setOf("jpg", "jpeg", "png", "gif", "webp")

        private val ROOT_COLS = arrayOf(
            Root.COLUMN_ROOT_ID, Root.COLUMN_DOCUMENT_ID, Root.COLUMN_TITLE, Root.COLUMN_SUMMARY, Root.COLUMN_ICON, Root.COLUMN_FLAGS,
        )
        private val DOC_COLS = arrayOf(
            Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE, Document.COLUMN_SIZE,
            Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS,
        )

        fun authority(context: Context) = context.packageName + ".documents"

        /** Signing in or out changes whether xzdrive shows in the picker. */
        fun rootsChanged(context: Context) {
            context.contentResolver.notifyChange(DocumentsContract.buildRootsUri(authority(context)), null)
        }

        private fun ext(name: String) = name.substringAfterLast('.', "").lowercase()
        private fun millis(iso: String): Long? = runCatching { Instant.parse(iso).toEpochMilli() }.getOrNull()
    }
}
