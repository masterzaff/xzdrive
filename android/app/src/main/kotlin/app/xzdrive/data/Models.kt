package app.xzdrive.data

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

// Shapes from api/openapi.yaml. Unknown fields are ignored, so the server
// can grow without breaking the app.

@Serializable
data class Status(
    val setUp: Boolean,
    val encryption: String, // uninitialized, locked, unlocked
    val autoUnlock: Boolean = false,
    val authenticated: Boolean = false,
    val version: String = "",
    /** Where the web app is; older servers don't say. */
    val webUrl: String? = null,
) {
    val locked get() = encryption == "locked"
}

@Serializable
data class Mount(
    val name: String,
    val type: String, // local, webdav, drive
    val root: String = "",
    val encryptDefault: Boolean = false,
    val available: Boolean = true,
    val error: String? = null,
    /** The drive's space, when the provider reports it. */
    val usage: Usage? = null,
)

@Serializable
data class Usage(val total: Long? = null, val used: Long? = null, val free: Long? = null) {
    /** How full, 0–1, when the total is known. */
    val fraction: Float? get() = if (total != null && total > 0 && free != null) ((total - free).toFloat() / total).coerceIn(0f, 1f) else null
}

@Serializable
data class Entry(
    val path: String,
    val name: String,
    val isDir: Boolean,
    val size: Long,
    val modTime: String,
    val encrypted: Boolean = false,
    val version: String? = null,
    val duplicate: Boolean = false,
)

@Serializable
data class Listing(val entries: List<Entry>, val stale: Boolean = false)

@Serializable
data class SearchHit(val path: String, val name: String, val isDir: Boolean)

@Serializable
data class SearchResult(val results: List<SearchHit>, val truncated: Boolean = false, val indexing: Boolean = false)

@Serializable
data class Favorite(val path: String, val name: String, val isDir: Boolean, val addedAt: String)

@Serializable
data class RecentFile(val path: String, val name: String, val action: String, val at: String)

@Serializable
data class Link(val url: String, val expiresAt: String)

@Serializable
data class Skipped(val path: String, val why: String)

@Serializable
data class JobProgress(
    val items: Int = 0,
    val itemsDone: Int = 0,
    val bytes: Long = 0,
    val bytesDone: Long = 0,
    val current: String? = null,
    val skipped: List<Skipped> = emptyList(),
    val skippedCount: Int = 0,
)

@Serializable
data class Job(
    val id: String,
    val kind: String, // transfer, convert, backup
    val state: String, // queued, running, done, failed, canceled
    val params: JsonObject = JsonObject(emptyMap()),
    val attempts: Int = 0,
    val maxAttempts: Int = 0,
    val nextRunAt: String? = null,
    val error: String? = null,
    val reason: String? = null,
    val progress: JobProgress = JobProgress(),
    val createdAt: String = "",
) {
    val active get() = state == "queued" || state == "running"
}

@Serializable
data class ApiError(val code: String = "", val message: String = "")

@Serializable
data class UploadSession(
    val id: String,
    val path: String,
    val size: Long,
    val offset: Long,
    val chunkMax: Long,
    val encrypt: Boolean = false,
    val state: String,
    val error: String? = null,
    val entry: Entry? = null,
)

@Serializable
data class Policy(val encrypt: Boolean, val source: String, val from: String? = null)

/** One item of a copy or move: [to] is the full new path. */
data class Transfer(val from: String, val to: String, val replace: Boolean = false)

@Serializable
data class TrashItem(
    val id: String,
    /** Where it was. */
    val path: String,
    val name: String,
    val isDir: Boolean,
    val size: Long = -1,
    val encrypted: Boolean = false,
    val deletedAt: String,
    /** False while its drive can't be reached. */
    val available: Boolean = true,
)
