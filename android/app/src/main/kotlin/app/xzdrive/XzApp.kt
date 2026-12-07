package app.xzdrive

import android.app.Application
import android.content.Context
import app.xzdrive.data.Api
import app.xzdrive.data.Backups
import app.xzdrive.data.Offline
import app.xzdrive.data.Uploads
import coil3.ImageLoader
import coil3.SingletonImageLoader
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import coil3.request.crossfade

class XzApp : Application(), SingletonImageLoader.Factory {
    lateinit var api: Api
        private set
    val uploads by lazy { Uploads(this) }
    val backups by lazy { Backups(this) }
    val offline by lazy { Offline(this) }

    override fun onCreate() {
        super.onCreate()
        api = Api(this)
    }

    // Thumbnails go through the API client, so they carry the session.
    override fun newImageLoader(context: Context): ImageLoader =
        ImageLoader.Builder(context)
            .components { add(OkHttpNetworkFetcherFactory(callFactory = { api.client })) }
            .crossfade(true)
            .build()
}

val Context.api: Api get() = (applicationContext as XzApp).api
val Context.uploads: Uploads get() = (applicationContext as XzApp).uploads
val Context.backups: Backups get() = (applicationContext as XzApp).backups
val Context.offline: Offline get() = (applicationContext as XzApp).offline
