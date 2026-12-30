package com.mooncast.app.player

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.net.Uri
import android.util.LruCache
import android.view.View
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.SeekBar
import android.widget.TextView
import android.view.Gravity
import android.os.SystemClock
import java.util.Locale
import com.mooncast.app.api.MoonCastApiClient
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Request
import okhttp3.Response
import java.io.IOException
import java.util.concurrent.TimeUnit

/** Only display server JPEGs. The playback engine is never used for preview seeks. */
internal class SeekPreviewOverlay(private val host: FrameLayout, private val api: MoonCastApiClient) {
    private val client = api.httpClient.newBuilder().followRedirects(false)
        .callTimeout(8, TimeUnit.SECONDS).build()
    private val cache = LruCache<Frame, Bitmap>(24)
    private val xy = IntArray(2)
    private val origin = IntArray(2)
    private val density = host.resources.displayMetrics.density
    private val image = ImageView(host.context)
    private val stamp = TextView(host.context).apply {
        setTextColor(Color.WHITE)
        setBackgroundColor(0xAA000000.toInt())
        gravity = Gravity.CENTER
        textSize = 14f
    }
    private val picture = FrameLayout(host.context).apply {
        addView(image, FrameLayout.LayoutParams(-1, -1))
        addView(stamp, FrameLayout.LayoutParams(-1, -2, Gravity.BOTTOM))
        visibility = View.GONE
        background = GradientDrawable().apply {
            cornerRadius = 8 * density
            setColor(Color.BLACK)
        }
        clipToOutline = true
        elevation = 6 * density
        host.addView(this, FrameLayout.LayoutParams(1, 1))
    }
    private data class Frame(val fid: String, val tier: String, val ms: Long)
    private var targetFrame: Frame? = null
    private var shown: Frame? = null
    private var call: Call? = null
    private var lastStart = 0L
    private val fetchLatest = Runnable { targetFrame?.let { request(it) } }

    fun hide() {
        targetFrame = null
        shown = null
        host.removeCallbacks(fetchLatest)
        call?.cancel()
        call = null
        picture.visibility = View.GONE
        image.setImageDrawable(null)
    }

    fun update(fid: String, tier: String, bar: SeekBar?, target: Long, duration: Long) {
        if (host.width == 0 || host.height == 0) return
        val ms = target.coerceIn(0, duration - 1)
        val width = minOf((176 * density).toInt(), host.width / 2, host.height * 2 / 3)
        val height = width * 9 / 16
        if (picture.layoutParams.width != width) picture.layoutParams = FrameLayout.LayoutParams(width, height)
        var center = host.width / 2f
        var bottom = host.height * .39f
        if (bar != null && bar.isShown && bar.width > 0) {
            bar.getLocationInWindow(xy)
            host.getLocationInWindow(origin)
            val frac = ms.toDouble() / duration
            val ratio = if (bar.layoutDirection == View.LAYOUT_DIRECTION_RTL) 1.0 - frac else frac
            center = xy[0] - origin[0] + bar.paddingLeft +
                (ratio * (bar.width - bar.paddingLeft - bar.paddingRight)).toFloat()
            bottom = xy[1] - origin[1] - 10 * density
        }
        picture.x = (center - width / 2f).coerceIn(0f, (host.width - width).toFloat())
        picture.y = (bottom - height).coerceAtLeast(0f)
        val sec = ms / 1000
        stamp.text = if (sec >= 3600) String.format(Locale.US, "%d:%02d:%02d", sec / 3600, sec / 60 % 60, sec % 60)
            else String.format(Locale.US, "%02d:%02d", sec / 60, sec % 60)
        val next = Frame(fid, tier, ms / 5000 * 5000)
        val old = targetFrame
        if (next == old) return
        if (old != null && (old.fid != fid || old.tier != tier)) hide()
        targetFrame = next
        if (shown != null && shown != next) picture.visibility = View.GONE
        cache.get(next)?.let {
            host.removeCallbacks(fetchLatest)
            call?.cancel()
            call = null
            display(next, it)
            return
        }
        // Keep a single in-flight request. Repeats replace the queued time, never
        // restart the delay, so a held D-pad key can still receive pictures.
        if (call == null) {
            host.removeCallbacks(fetchLatest)
            if (old == null) lastStart = SystemClock.uptimeMillis() - 120
            schedule()
        }
    }

    private fun schedule() {
        host.postDelayed(fetchLatest, (lastStart + 300 - SystemClock.uptimeMillis()).coerceAtLeast(0L))
    }

    private fun display(frame: Frame, bitmap: Bitmap) {
        shown = frame
        image.setImageBitmap(bitmap)
        picture.visibility = View.VISIBLE
    }

    private fun request(frame: Frame) {
        val url = api.resolveAbsoluteUrl("/api/v1/play/${Uri.encode(frame.fid)}/frame?tier=${frame.tier}&ms=${frame.ms}")
        val req = Request.Builder().url(url).apply {
            api.authHeadersMap().forEach { (name, value) -> header(name, value) }
        }.build()
        lastStart = SystemClock.uptimeMillis()
        val active = client.newCall(req)
        call = active
        active.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) = finish(frame, call, null)
            override fun onResponse(call: Call, response: Response) {
                val bitmap = try { response.use { decode(it) } } catch (_: IOException) { null }
                finish(frame, call, bitmap)
            }
        })
    }

    private fun finish(frame: Frame, active: Call, bitmap: Bitmap?) {
        host.post {
            if (call !== active || !host.isAttachedToWindow) return@post
            call = null
            val latest = targetFrame ?: return@post
            if (bitmap != null) {
                cache.put(frame, bitmap)
                if (latest == frame) display(frame, bitmap)
            } else {
                picture.visibility = View.GONE
            }
            if (latest != frame) schedule()
        }
    }

    private fun decode(response: Response): Bitmap? {
        val body = response.body ?: return null
        if (response.code != 200 || body.contentType()?.subtype != "jpeg" || body.contentLength() > 262144) return null
        val source = body.source()
        if (source.request(262145)) return null
        val bytes = source.readByteArray()
        val opts = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)
        if (opts.outWidth != 320 || opts.outHeight != 180) return null
        return BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
    }
}
