package app.xzdrive.data

import android.content.Context
import android.net.Uri
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.add
import kotlinx.serialization.json.addJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.File
import java.io.IOException
import java.util.concurrent.TimeUnit

class ApiException(val status: Int, val code: String, message: String) : IOException(message) {
    val unauthorized get() = status == 401
    val locked get() = code == "locked"
}

private val Context.store by preferencesDataStore("xzdrive")
private val KEY_SERVER = stringPreferencesKey("server")
private val KEY_SESSION = stringPreferencesKey("session")

private const val COOKIE = "xzd_session"

/** The xzdrive server: sign-in, and the calls the app makes. */
class Api(private val context: Context) {
    val json = Json {
        ignoreUnknownKeys = true
        explicitNulls = false
        coerceInputValues = true
    }

    @Volatile
    var server: HttpUrl? = null
        private set

    @Volatile
    private var session: String? = null

    private val _signedIn = MutableStateFlow<Boolean?>(null) // null: not loaded yet
    val signedIn: StateFlow<Boolean?> = _signedIn

    /** The session cookie goes only to the server signed in to. */
    val client: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .addInterceptor { chain ->
            val req = chain.request()
            val s = server
            val tok = session
            val out = if (s != null && tok != null && req.url.host == s.host && req.url.port == s.port) {
                req.newBuilder().header("Cookie", "$COOKIE=$tok").build()
            } else {
                req
            }
            chain.proceed(out)
        }
        .build()

    suspend fun load() {
        val prefs = context.store.data.first()
        server = prefs[KEY_SERVER]?.toHttpUrlOrNull()
        session = prefs[KEY_SESSION]
        _signedIn.value = server != null && session != null
    }

    val serverText: String get() = server?.toString()?.trimEnd('/') ?: ""

    // --- sign in ---

    /** Normalizes what the user typed: adds https:// when no scheme is given. */
    fun parseServer(input: String): HttpUrl? {
        val t = input.trim().trimEnd('/')
        if (t.isEmpty()) return null
        val withScheme = if (t.startsWith("http://") || t.startsWith("https://")) t else "https://$t"
        return withScheme.toHttpUrlOrNull()
    }

    suspend fun signIn(url: HttpUrl, password: String) = withContext(Dispatchers.IO) {
        val st = get<Status>(url, "/v1/status")
        if (!st.setUp) throw ApiException(0, "not_set_up", "This server isn't set up yet. Set it up in the web app first.")
        val req = Request.Builder()
            .url(url.resolve("/v1/session")!!)
            .post(buildJsonObject { put("password", password) }.toBody())
            .build()
        client.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) throw error(resp.code, resp.body.string())
            val tok = resp.headers("Set-Cookie")
                .firstNotNullOfOrNull { c -> c.split(';').first().trim().takeIf { it.startsWith("$COOKIE=") } }
                ?.substringAfter('=')
                ?: throw ApiException(resp.code, "", "The server didn't start a session.")
            server = url
            session = tok
            context.store.edit {
                it[KEY_SERVER] = url.toString()
                it[KEY_SESSION] = tok
            }
            _signedIn.value = true
            DocsProvider.rootsChanged(context)
        }
    }

    suspend fun signOut() {
        runCatching { send("DELETE", "/v1/session") }
        forget()
    }

    private suspend fun forget() {
        session = null
        context.store.edit { it.remove(KEY_SESSION) }
        _signedIn.value = false
        DocsProvider.rootsChanged(context)
    }

    // --- calls ---

    suspend fun status(): Status = get("/v1/status")
    suspend fun mounts(): List<Mount> = get("/v1/mounts")
    suspend fun list(path: String, refresh: Boolean = false): Listing =
        get("/v1/fs/list", mapOf("path" to path) + if (refresh) mapOf("refresh" to "true") else emptyMap())

    suspend fun stat(path: String): Entry = get("/v1/fs/stat", mapOf("path" to path))
    suspend fun search(q: String): SearchResult = get("/v1/search", mapOf("q" to q))
    suspend fun favorites(): List<Favorite> = get("/v1/favorites")
    suspend fun recent(): List<RecentFile> = get("/v1/recent")
    suspend fun jobs(): List<Job> = get("/v1/jobs")

    suspend fun addFavorite(path: String) = send("POST", "/v1/favorites", buildJsonObject { put("path", path) })
    suspend fun removeFavorite(path: String) = send("DELETE", "/v1/favorites", query = mapOf("path" to path))
    suspend fun renameMount(name: String, to: String) = send("PATCH", "/v1/mounts/$name", buildJsonObject { put("name", to) })
    suspend fun mkdir(path: String) = send("POST", "/v1/fs/mkdir", buildJsonObject { put("path", path) })
    suspend fun move(from: String, to: String) = send("POST", "/v1/fs/move", buildJsonObject {
        put("from", from)
        put("to", to)
    })

    suspend fun trash(path: String): TrashItem = post("/v1/fs/delete", buildJsonObject { put("path", path) })
    suspend fun trashList(): List<TrashItem> = get("/v1/trash")
    suspend fun restore(id: String) = send("POST", "/v1/trash/${Uri.encode(id)}/restore")
    suspend fun purge(id: String) = send("DELETE", "/v1/trash/${Uri.encode(id)}")
    suspend fun emptyTrash() = send("DELETE", "/v1/trash")

    /** Copies or moves items (also between drives) as a background job. */
    suspend fun transfer(move: Boolean, items: List<Transfer>) = send("POST", "/v1/jobs/transfer", buildJsonObject {
        put("move", move)
        putJsonArray("items") {
            items.forEach { t ->
                addJsonObject {
                    put("from", t.from)
                    put("to", t.to)
                    if (t.replace) put("replace", true)
                }
            }
        }
    })

    /** Encrypts or decrypts files and whole folders as a background job; folders also get that policy with [setPolicy]. */
    suspend fun convertMany(paths: List<String>, encrypt: Boolean, setPolicy: Boolean) = send("POST", "/v1/jobs/convert", buildJsonObject {
        putJsonArray("paths") { paths.forEach { add(it) } }
        put("encrypt", encrypt)
        if (setPolicy) put("setPolicy", true)
    })
    suspend fun convert(path: String, encrypt: Boolean) = send("POST", "/v1/fs/convert", buildJsonObject {
        put("path", path)
        put("encrypt", encrypt)
    })

    // A wrong passphrase is a 401 too: it mustn't sign the app out.
    suspend fun unlock(passphrase: String) {
        exec("POST", "/v1/encryption/unlock", buildJsonObject { put("passphrase", passphrase) }, emptyMap(), signOutOn401 = false)
    }
    suspend fun lock() = send("POST", "/v1/encryption/lock")
    suspend fun cancelJob(id: String) = send("POST", "/v1/jobs/$id/cancel")
    suspend fun retryJob(id: String) = send("POST", "/v1/jobs/$id/retry")

    /**
     * A short-lived signed URL for the file. The server builds it from its
     * public address, which may not be reachable from the phone, so it is
     * moved onto the address the app signed in with.
     */
    suspend fun link(path: String, download: Boolean = false): String {
        val l: Link = post("/v1/fs/link", buildJsonObject {
            put("path", path)
            put("download", download)
        })
        val signed = l.url.toHttpUrlOrNull() ?: return url(l.url).toString()
        return url(signed.encodedPath).newBuilder().encodedQuery(signed.encodedQuery).build().toString()
    }

    fun thumbUrl(e: Entry, size: Int = 128): String =
        url("/v1/fs/thumb").newBuilder()
            .addQueryParameter("path", e.path)
            .addQueryParameter("size", size.toString())
            .apply { e.version?.let { addQueryParameter("v", it) } }
            .build().toString()

    /** Downloads a signed URL to dest, reporting bytes received. */
    suspend fun download(signedUrl: String, dest: File, onProgress: (Long) -> Unit = {}) = withContext(Dispatchers.IO) {
        val req = Request.Builder().url(signedUrl).build()
        client.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) throw error(resp.code, resp.body.string())
            dest.parentFile?.mkdirs()
            val tmp = File(dest.path + ".part")
            resp.body.byteStream().use { input ->
                tmp.outputStream().use { out ->
                    val buf = ByteArray(64 * 1024)
                    var total = 0L
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        out.write(buf, 0, n)
                        total += n
                        onProgress(total)
                    }
                }
            }
            if (!tmp.renameTo(dest)) throw IOException("Couldn't save ${dest.name}")
        }
    }

    /**
     * Why a signed URL fails to load (e.g. a damaged file, or one encrypted
     * with another key): the server's message, or null when it loads fine.
     */
    suspend fun probe(signedUrl: String): String? = withContext(Dispatchers.IO) {
        runCatching {
            val req = Request.Builder().url(signedUrl).header("Range", "bytes=0-0").build()
            client.newCall(req).execute().use { resp ->
                if (resp.isSuccessful) null else error(resp.code, resp.body.string()).message
            }
        }.getOrElse { it.friendly() }
    }

    // --- uploads ---

    suspend fun policy(path: String): Policy = get("/v1/fs/policy", mapOf("path" to path))

    suspend fun createUpload(path: String, size: Long, modTime: String?, encrypt: Boolean?): UploadSession =
        post("/v1/uploads", buildJsonObject {
            put("path", path)
            put("size", size)
            modTime?.let { put("modTime", it) }
            encrypt?.let { put("encrypt", it) }
        })

    /** The session, or null once it expired or was cancelled. */
    suspend fun getUpload(id: String): UploadSession? = try {
        get("/v1/uploads/$id")
    } catch (e: ApiException) {
        if (e.status == 404) null else throw e
    }

    suspend fun cancelUpload(id: String) = send("DELETE", "/v1/uploads/$id")

    /**
     * Sends one chunk at offset. A 409 (the server has a different offset)
     * isn't an error: the returned session says where to continue from.
     */
    suspend fun appendUpload(id: String, offset: Long, buf: ByteArray, n: Int): UploadSession = withContext(Dispatchers.IO) {
        val req = Request.Builder()
            .url(url("/v1/uploads/$id"))
            .header("Upload-Offset", offset.toString())
            .patch(buf.toRequestBody("application/offset+octet-stream".toMediaType(), 0, n))
            .build()
        client.newCall(req).execute().use { resp ->
            val text = resp.body.string()
            if (resp.isSuccessful || resp.code == 409) return@withContext json.decodeFromString<UploadSession>(text)
            val err = error(resp.code, text)
            if (err.unauthorized) forget()
            throw err
        }
    }

    // --- plumbing ---

    private fun url(path: String): HttpUrl {
        val s = server ?: throw ApiException(401, "unauthorized", "Not signed in")
        return s.resolve(path) ?: throw IOException("Bad path $path")
    }

    private suspend inline fun <reified T> get(path: String, query: Map<String, String> = emptyMap()): T =
        json.decodeFromString(exec("GET", path, null, query))

    private suspend inline fun <reified T> get(base: HttpUrl, path: String): T =
        withContext(Dispatchers.IO) {
            client.newCall(Request.Builder().url(base.resolve(path)!!).build()).execute().use { resp ->
                val text = resp.body.string()
                if (!resp.isSuccessful) throw error(resp.code, text)
                json.decodeFromString<T>(text)
            }
        }

    private suspend inline fun <reified T> post(path: String, body: JsonObject): T =
        json.decodeFromString(exec("POST", path, body, emptyMap()))

    suspend fun send(method: String, path: String, body: JsonObject? = null, query: Map<String, String> = emptyMap()) {
        exec(method, path, body, query)
    }

    private suspend fun exec(
        method: String,
        path: String,
        body: JsonObject?,
        query: Map<String, String>,
        signOutOn401: Boolean = true,
    ): String {
        val u = url(path).newBuilder().apply { query.forEach { (k, v) -> addQueryParameter(k, v) } }.build()
        val reqBody = body?.toBody() ?: if (method == "GET" || method == "DELETE") null else JsonObject(emptyMap()).toBody()
        val req = Request.Builder().url(u).method(method, reqBody).build()
        val (code, text) = withContext(Dispatchers.IO) {
            client.newCall(req).execute().use { it.code to it.body.string() }
        }
        if (code in 200..299) return text
        val err = error(code, text)
        if (err.unauthorized && signOutOn401) forget()
        throw err
    }

    private fun error(code: Int, text: String): ApiException {
        val e = runCatching { json.decodeFromString<ApiError>(text) }.getOrNull()
        val msg = e?.message?.takeIf { it.isNotBlank() } ?: "The server answered $code"
        return ApiException(code, e?.code ?: "", msg.replaceFirstChar { it.uppercase() })
    }

    private fun JsonObject.toBody() = toString().toRequestBody("application/json".toMediaType())
}

/** Human message for any failure. */
fun Throwable.friendly(): String = when (this) {
    is ApiException -> message ?: "Something went wrong"
    is java.net.UnknownHostException -> "Can't find that server. Check the address."
    is java.net.ConnectException -> "Can't connect to the server."
    is java.net.SocketTimeoutException -> "The server took too long to answer."
    is javax.net.ssl.SSLException -> "Secure connection failed: ${message ?: "certificate problem"}"
    else -> message ?: toString()
}

/** Parent folder of an xzdrive path ("/gdrive/a/b" → "/gdrive/a"; a mount root → "/"). */
fun parentOf(path: String): String {
    val i = path.trimEnd('/').lastIndexOf('/')
    return if (i <= 0) "/" else path.substring(0, i)
}

fun join(dir: String, name: String) = if (dir == "/") "/$name" else "$dir/$name"
