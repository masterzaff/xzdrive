package app.xzdrive.data

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.Uri
import androidx.core.app.NotificationCompat
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.ForegroundInfo
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import app.xzdrive.MainActivity
import app.xzdrive.R
import app.xzdrive.api
import app.xzdrive.uploads
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import java.io.FileNotFoundException
import java.io.IOException
import java.io.InputStream

/**
 * Works through the upload queue, two files at a time, as a foreground
 * service with a progress notification. Network trouble leaves the item
 * queued and the worker is retried later; the server keeps what arrived.
 */
class UploadWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    private val api = context.api
    private val queue = context.uploads
    private val notes = context.getSystemService(NotificationManager::class.java)

    override suspend fun doWork(): Result {
        if (api.server == null) api.load()
        channel(applicationContext)
        var offline = false
        var backedUp = false
        while (true) {
            // Backup files wait for Wi-Fi or charging when those are set; the backup's own run starts them.
            val batch = queue.pending().filter { it.backupOf == null || Backups.allowedNow(applicationContext) }
            if (batch.isEmpty()) break
            if (batch.any { it.backupOf != null }) backedUp = true
            runCatching { setForeground(foreground()) } // not allowed from the background on newer Android; it still runs a while
            val sending = Semaphore(PARALLEL)
            coroutineScope {
                batch.forEach { u ->
                    launch {
                        try {
                            upload(u, sending)
                        } catch (e: CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            if (isTransient(e)) {
                                offline = true
                                queue.update(u.id) { it.copy(state = Upload.State.Queued, error = e.friendly()) }
                            } else {
                                fail(u.id, e)
                            }
                        }
                    }
                }
            }
            if (offline) break
        }
        queue.trim()
        summary()
        // The next batch of a folder backup (it queues a limited number at a time).
        if (backedUp && !offline && queue.all.value.none { it.backupOf != null && it.active }) Backups.runNow(applicationContext)
        return if (offline) Result.retry() else Result.success()
    }

    private suspend fun fail(id: String, e: Throwable) {
        val locked = e is ApiException && e.locked
        queue.update(id) {
            it.copy(
                state = if (locked) Upload.State.Waiting else Upload.State.Failed,
                error = when {
                    locked -> "Waiting for encryption to be unlocked"
                    e is FileNotFoundException || e is SecurityException -> "The file on this phone can't be read any more"
                    else -> e.friendly()
                },
            )
        }
    }

    private suspend fun upload(start: Upload, sending: Semaphore) {
        var u = start
        sending.withPermit {
            u = queue.get(u.id) ?: return // cancelled meanwhile
            queue.update(u.id) { it.copy(state = Upload.State.Uploading, error = null) }
            val known = u.sessionId?.let { api.getUpload(it) }
            val s0 = if (known == null || known.state == "failed" && known.offset < known.size) {
                api.createUpload(u.path, u.size, u.modTime, u.encrypt).also { n ->
                    queue.update(u.id) { it.copy(sessionId = n.id, encrypted = n.encrypt) }
                }
            } else {
                known
            }
            val s = send(u.id, Uri.parse(u.uri), s0)
            if (s.state == "receiving") throw IOException("Upload stopped early")
        }
        finish(u.id, u.sessionId ?: queue.get(u.id)?.sessionId ?: return)
    }

    /** Sends the bytes the server doesn't have yet, following its offset. */
    private suspend fun send(id: String, uri: Uri, first: UploadSession): UploadSession = withContext(Dispatchers.IO) {
        var s = first
        val chunk = minOf(s.chunkMax, CHUNK.toLong()).toInt().coerceAtLeast(64 * 1024)
        val buf = ByteArray(chunk)
        var input: InputStream? = null
        var pos = -1L
        try {
            while (s.state == "receiving" && s.offset < s.size) {
                if (queue.get(id) == null || isStopped) throw CancellationException()
                if (pos != s.offset) {
                    input?.close()
                    input = open(uri).also { skipFully(it, s.offset) }
                    pos = s.offset
                }
                val n = readFully(input!!, buf, minOf(chunk.toLong(), s.size - s.offset).toInt())
                if (n <= 0) throw IOException("The file on this phone got shorter")
                val next = api.appendUpload(s.id, s.offset, buf, n)
                pos = if (next.offset == s.offset + n) pos + n else -1 // anything else: reopen at the server's offset
                s = next
                queue.update(id, persist = false) { it.copy(sent = s.offset) }
                progress()
            }
            if (s.state == "receiving" && s.offset == s.size) {
                // An empty file, or every byte sent but not yet committed: an empty chunk at the end finishes it.
                s = api.appendUpload(s.id, s.size, buf, 0)
            }
            s
        } finally {
            input?.close()
        }
    }

    /** The server encrypts and stores the file; wait for it outside the sending slots. */
    private suspend fun finish(id: String, session: String) {
        queue.update(id) { it.copy(state = Upload.State.Finalizing) }
        var retried = 0
        var wait = 1000L
        while (true) {
            if (queue.get(id) == null) return
            val s = api.getUpload(session) ?: throw ApiException(404, "", "The server lost this upload. Retry to send it again.")
            when (s.state) {
                "done" -> {
                    queue.update(id) { it.copy(state = Upload.State.Done, sent = it.size, error = null, encrypted = s.entry?.encrypted ?: s.encrypt) }
                    queue.get(id)?.let { queue.release(it); applicationContext.backupDone(it) }
                    return
                }
                "failed" -> {
                    // A provider hiccup: the server still has the bytes, so ask it to try again.
                    if (retried++ >= 2) throw ApiException(0, "", s.error ?: "The server couldn't store the file")
                    api.appendUpload(s.id, s.size, ByteArray(0), 0)
                }
                "receiving" -> {
                    // The hash didn't match: send it again.
                    queue.update(id) { it.copy(state = Upload.State.Queued, sent = s.offset) }
                    throw IOException(s.error ?: "The file arrived damaged")
                }
            }
            delay(wait)
            wait = minOf(wait * 2, 5000L)
        }
    }

    private fun open(uri: Uri): InputStream =
        applicationContext.contentResolver.openInputStream(uri) ?: throw FileNotFoundException(uri.toString())

    private fun skipFully(input: InputStream, n: Long) {
        var left = n
        while (left > 0) {
            val k = input.skip(left)
            if (k <= 0) {
                if (input.read() < 0) throw IOException("The file on this phone got shorter")
                left--
            } else {
                left -= k
            }
        }
    }

    private fun readFully(input: InputStream, buf: ByteArray, want: Int): Int {
        var got = 0
        while (got < want) {
            val k = input.read(buf, got, want - got)
            if (k < 0) break
            got += k
        }
        return got
    }

    private fun isTransient(e: Throwable): Boolean = when (e) {
        is ApiException -> e.status >= 500 || e.status == 429 // the server is busy or restarting
        is FileNotFoundException -> false
        is IOException -> true
        else -> false
    }

    // --- notifications ---

    private var lastNote = 0L

    private fun progress() {
        val now = System.currentTimeMillis()
        if (now - lastNote < 1000) return
        lastNote = now
        runCatching { notes.notify(ONGOING, note()) }
    }

    private fun note(): android.app.Notification {
        val items = queue.all.value.filter { it.active }
        val size = items.sumOf { it.size }.coerceAtLeast(1)
        val sent = items.sumOf { it.sent }
        val title = if (items.size == 1) "Uploading ${items[0].name}" else "Uploading ${items.size} files"
        return NotificationCompat.Builder(applicationContext, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_upload)
            .setContentTitle(title)
            .setContentText("${human(sent)} of ${human(size)}")
            .setProgress(1000, (sent * 1000 / size).toInt(), false)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(openApp(applicationContext))
            .build()
    }

    private fun foreground() = ForegroundInfo(ONGOING, note(), ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)

    private fun summary() {
        val recent = queue.all.value.filter { it.at >= startedAt }
        val failed = recent.count { it.state == Upload.State.Failed }
        val done = recent.count { it.state == Upload.State.Done }
        val waiting = recent.count { it.state == Upload.State.Waiting }
        val text = listOfNotNull(
            if (done > 0) "$done uploaded" else null,
            if (failed > 0) "$failed failed" else null,
            if (waiting > 0) "$waiting waiting for unlock" else null,
        ).joinToString(" · ")
        if (text.isEmpty() || (failed == 0 && waiting == 0 && done == 0)) return
        val n = NotificationCompat.Builder(applicationContext, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_upload)
            .setContentTitle(if (failed > 0 || waiting > 0) "Some uploads didn't finish" else "Uploads finished")
            .setContentText(text)
            .setAutoCancel(true)
            .setContentIntent(openApp(applicationContext))
            .build()
        runCatching { notes.notify(SUMMARY, n) }
    }

    private val startedAt = System.currentTimeMillis() - 1000

    companion object {
        private const val PARALLEL = 2
        private const val CHUNK = 8 shl 20
        private const val CHANNEL = "uploads"
        private const val ONGOING = 1001
        private const val SUMMARY = 1002
        private const val NAME = "uploads"

        fun start(context: Context) {
            val req = OneTimeWorkRequestBuilder<UploadWorker>()
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .build()
            // APPEND: a run that is just finishing still leaves one to pick up new items.
            WorkManager.getInstance(context).enqueueUniqueWork(NAME, ExistingWorkPolicy.APPEND_OR_REPLACE, req)
        }

        fun channel(context: Context) {
            val nm = context.getSystemService(NotificationManager::class.java)
            nm.createNotificationChannel(NotificationChannel(CHANNEL, "Uploads", NotificationManager.IMPORTANCE_LOW))
        }

        private fun openApp(context: Context): PendingIntent = PendingIntent.getActivity(
            context, 0,
            Intent(context, MainActivity::class.java).setAction(MainActivity.SHOW_ACTIVITY).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )

        private fun human(b: Long): String = when {
            b >= 1L shl 30 -> "%.1f GB".format(b / (1L shl 30).toDouble())
            b >= 1L shl 20 -> "%.1f MB".format(b / (1L shl 20).toDouble())
            b >= 1L shl 10 -> "%.0f KB".format(b / (1L shl 10).toDouble())
            else -> "$b B"
        }
    }
}
