package app.xzdrive

import android.app.Application
import android.content.Context
import app.xzdrive.data.Api
import coil3.ImageLoader
import coil3.SingletonImageLoader
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import coil3.request.crossfade

class XzApp : Application(), SingletonImageLoader.Factory {
    lateinit var api: Api
        private set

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
