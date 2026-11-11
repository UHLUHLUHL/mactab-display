package com.androidmac.client

import android.annotation.SuppressLint
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.os.Bundle
import android.view.*
import android.widget.Button
import android.widget.FrameLayout
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.doOnLayout
import com.androidmac.client.protocol.DisplayConfig
import com.androidmac.client.protocol.Rect
import com.androidmac.client.service.DisplaySession
import kotlinx.coroutines.suspendCancellableCoroutine
import org.json.JSONArray
import org.json.JSONObject
import kotlin.coroutines.resume
import kotlin.math.roundToInt

class DisplayActivity : AppCompatActivity(), DisplaySession.Listener {
    private lateinit var root: FrameLayout
    private lateinit var surface: SurfaceView
    private lateinit var statusText: TextView
    private lateinit var pad: PadView
    private var session: DisplaySession? = null
    private var config: DisplayConfig? = null
    private var started = false
    private var failure = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        window.insetsController?.apply {
            hide(WindowInsets.Type.systemBars()); systemBarsBehavior = WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        }
        root = FrameLayout(this).apply { setBackgroundColor(Color.BLACK) }
        surface = SurfaceView(this)
        root.addView(surface, FrameLayout.LayoutParams(-1, -1))
        pad = PadView(); root.addView(pad, FrameLayout.LayoutParams(-1, -1))
        statusText = TextView(this).apply { setTextColor(Color.LTGRAY); textSize = 13f; setPadding(20, 12, 20, 12); text = "연결 준비 중" }
        root.addView(statusText, FrameLayout.LayoutParams(-2, -2, Gravity.TOP or Gravity.START))
        root.addView(Button(this).apply { text = "연결 종료"; setOnClickListener { session?.close(); finish() } },
            FrameLayout.LayoutParams(-2, -2, Gravity.TOP or Gravity.END))
        setContentView(root)
        root.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> if (config != null && session?.pen?.contact != true) layoutConfig() }
        surface.holder.addCallback(object : SurfaceHolder.Callback {
            override fun surfaceCreated(holder: SurfaceHolder) { root.doOnLayout { startSession() } }
            override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) = Unit
            override fun surfaceDestroyed(holder: SurfaceHolder) { session?.close() }
        })
    }
    private fun isStylus(event: MotionEvent) = (0 until event.pointerCount).any {
        event.getToolType(it) == MotionEvent.TOOL_TYPE_STYLUS || event.getToolType(it) == MotionEvent.TOOL_TYPE_ERASER
    }
    /** Stylus must reach the complete drawing area, including beneath the status/exit overlay. */
    private fun routeStylus(event: MotionEvent, touch: Boolean) {
        if (touch) pad.requestUnbufferedDispatch(event)
        val local = MotionEvent.obtain(event)
        val location = IntArray(2); pad.getLocationInWindow(location)
        local.offsetLocation(-location[0].toFloat(), -location[1].toFloat())
        try { session?.pen?.onEvent(local) } finally { local.recycle() }
        if (session?.pen?.contact != true) layoutConfig()
    }
    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        if (session?.pen?.enabled == true && isStylus(event)) { routeStylus(event, true); return true }
        return super.dispatchTouchEvent(event)
    }
    // Hover arrives here before any view. Routing it at this level keeps it from being split by child views
    // (the overlay would otherwise receive the hover and the pad a HOVER_EXIT).
    override fun dispatchGenericMotionEvent(event: MotionEvent): Boolean {
        if (session?.pen?.enabled == true && isStylus(event)) { routeStylus(event, false); return true }
        return super.dispatchGenericMotionEvent(event)
    }
    private fun startSession() {
        if (started || isFinishing) return
        started = true
        session = DisplaySession(this, this).also { it.start(intent.getStringExtra("host") ?: "", intent.getIntExtra("port", 9000)) }
    }
    override fun panel(): JSONObject {
        val d = display!!; val mode = d.mode
        return JSONObject().put("width", mode.physicalWidth).put("height", mode.physicalHeight)
            .put("refreshRates", JSONArray(d.supportedModes.filter { it.physicalWidth == mode.physicalWidth && it.physicalHeight == mode.physicalHeight }
                .map { it.refreshRate.toDouble() }.distinct())).put("currentRefresh", d.refreshRate.toDouble())
    }
    override fun panelRate() = display?.refreshRate ?: 0f
    override suspend fun prepare(config: DisplayConfig): Surface {
        check(surface.holder.surface.isValid) { "표시 Surface가 준비되지 않았습니다" }
        this.config = config
        layoutConfig()
        requestRate(if (config.hasVideo) config.fps.toFloat() else 120f)
        // Apply layout before declaring ready so input and visible content use the same rectangle.
        suspendCancellableCoroutine<Unit> { c -> root.doOnLayout { if (c.isActive) c.resume(Unit) } }
        return surface.holder.surface
    }
    private fun layoutConfig() {
        val c = config ?: return
        if (root.width <= 0 || root.height <= 0) return
        val rect = if (c.hasVideo) c.videoRect(root.width, root.height) else Rect(0f, 0f, root.width.toFloat(), root.height.toFloat())
        val lp = surface.layoutParams as FrameLayout.LayoutParams
        val w = rect.width.roundToInt(); val h = rect.height.roundToInt()
        val x = rect.x.roundToInt(); val y = rect.y.roundToInt()
        if (lp.width != w || lp.height != h || lp.leftMargin != x || lp.topMargin != y) {
            lp.width = w; lp.height = h; lp.leftMargin = x; lp.topMargin = y; surface.layoutParams = lp
        }
        if (c.hasVideo) surface.holder.setFixedSize(c.width, c.height)
        val inputRect = c.inputRect(root.width, root.height)
        session?.pen?.rect = inputRect
        pad.area = if (c.hasVideo) null else inputRect; pad.invalidate()
    }
    private fun requestRate(fps: Float) {
        val d = display ?: return
        val current = d.mode
        val modes = d.supportedModes.filter { it.physicalWidth == current.physicalWidth && it.physicalHeight == current.physicalHeight }
        val chosen = modes.filter { it.refreshRate >= fps - 0.5f }.minByOrNull { it.refreshRate } ?: modes.maxByOrNull { it.refreshRate }
        window.attributes = window.attributes.apply { preferredDisplayModeId = chosen?.modeId ?: 0; preferredRefreshRate = fps }
        surface.holder.surface.setFrameRate(fps, Surface.FRAME_RATE_COMPATIBILITY_FIXED_SOURCE, Surface.CHANGE_FRAME_RATE_ALWAYS)
    }
    override fun status(text: String) { if (!failure) statusText.text = text }
    override fun failed(message: String) { failure = true; statusText.text = "연결 종료 · $message" }
    override fun onStop() { session?.close(); if (!isFinishing) finish(); super.onStop() }
    override fun onDestroy() { session?.close(); super.onDestroy() }

    private inner class PadView : View(this@DisplayActivity) {
        var area: Rect? = null
        private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.rgb(59, 72, 93); strokeWidth = 2f; style = Paint.Style.STROKE }
        override fun onDraw(canvas: Canvas) {
            area?.let { canvas.drawColor(Color.rgb(10, 13, 19)); canvas.drawRect(it.x + 1, it.y + 1, it.x + it.width - 1, it.y + it.height - 1, paint) }
        }
        @SuppressLint("ClickableViewAccessibility")
        override fun onTouchEvent(event: MotionEvent): Boolean {
            requestUnbufferedDispatch(event)
            val handled = session?.pen?.onEvent(event) ?: false
            if (session?.pen?.contact != true) layoutConfig()
            return handled
        }
    }
}
