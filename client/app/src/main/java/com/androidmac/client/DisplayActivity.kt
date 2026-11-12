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
import com.androidmac.client.ui.*
import kotlinx.coroutines.suspendCancellableCoroutine
import org.json.JSONArray
import org.json.JSONObject
import kotlin.coroutines.resume
import kotlin.math.roundToInt

class DisplayActivity : AppCompatActivity(), DisplaySession.Listener {
    private lateinit var root: FrameLayout
    private lateinit var surface: SurfaceView
    private lateinit var statusText: TextView
    private lateinit var floating: com.androidmac.client.ui.FloatingPanel
    private var stylusToOverlay = false
    private lateinit var pad: PadView
    private var session: DisplaySession? = null
    private var config: DisplayConfig? = null
    private var started = false
    private var failure = false
    private lateinit var settings: ClientSettings

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        settings = ClientSettings(this)
        requestedOrientation = settings.requestedOrientation
        root = FrameLayout(this).apply { setBackgroundColor(Color.BLACK) }
        surface = SurfaceView(this)
        root.addView(surface, FrameLayout.LayoutParams(-1, -1))
        pad = PadView(); root.addView(pad, FrameLayout.LayoutParams(-1, -1))
        // Shown only until the screen is up and on failure; while video runs it would cover the Mac's menu bar.
        statusText = label("연결 준비 중", 15f).apply {
            gravity = Gravity.CENTER; setPadding(dp(22f), dp(12f), dp(22f), dp(12f))
            background = rounded(Palette.SURFACE, dp(22f).toFloat(), Palette.LINE, maxOf(1, dp(1f)))
        }
        root.addView(statusText, FrameLayout.LayoutParams(-2, -2, Gravity.CENTER))
        floating = com.androidmac.client.ui.FloatingPanel(this, settings) { session?.close(); finish() }.apply {
            setTitle(intent.getStringExtra("name")?.ifEmpty { null } ?: intent.getStringExtra("host") ?: "MacTab")
        }
        root.addView(floating, FrameLayout.LayoutParams(-1, -1))
        setContentView(root)
        // The decor view exists only after setContentView; insetsController crashed before it on One UI.
        window.insetsController?.apply {
            hide(WindowInsets.Type.systemBars()); systemBarsBehavior = WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        }
        root.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ ->
            if (root.width > 0) session?.setOrientation(root.height > root.width)
            if (config != null && session?.pen?.contact != true) layoutConfig()
        }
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
        session?.finger?.cancel() // the pen takes over from a finger gesture
        try { session?.pen?.onEvent(local) } finally { local.recycle() }
        if (session?.pen?.contact != true) layoutConfig()
    }
    override fun info(info: com.androidmac.client.ui.LinkInfo) = floating.update(info)
    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        // A pen touching down on the floating control operates it for that whole gesture instead of the Mac.
        if (event.actionMasked == MotionEvent.ACTION_DOWN) stylusToOverlay = isStylus(event) &&
            IntArray(2).also { floating.getLocationInWindow(it) }.let { floating.hits(event.x - it[0], event.y - it[1]) }
        if (stylusToOverlay) return super.dispatchTouchEvent(event)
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
        session = DisplaySession(this, this).also {
            it.start(intent.getStringExtra("host") ?: "", intent.getIntExtra("port", 9000), intent.getStringExtra("name") ?: "")
        }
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
        session?.finger?.rect = inputRect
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
    override fun status(text: String) {
        if (failure) return
        statusText.text = text
        floating.setMessage(text)
        if (text == "화면 연결됨") statusText.visibility = View.GONE
    }
    override fun reconnect(why: String) {
        if (isFinishing) return
        statusText.text = why; statusText.visibility = View.VISIBLE
        // The old session's sockets close first; the Mac waits for it before serving the new one.
        root.postDelayed({ if (!isFinishing && !failure) { session = null; started = false; startSession() } }, 300)
    }
    override fun failed(message: String) {
        failure = true; statusText.text = "연결 종료 · $message"; statusText.visibility = View.VISIBLE
        floating.setMessage("연결 종료 · $message", failed = true)
        pairDialog?.dismiss()
    }
    private var pairDialog: androidx.appcompat.app.AlertDialog? = null
    override suspend fun confirmPairing(code: String): Boolean = suspendCancellableCoroutine { c ->
        val shown = "${code.substring(0, 3)} ${code.substring(3)}"
        pairDialog = cardDialog("맥과 페어링", listOf(
            label("맥에 표시된 코드와 같은지 확인해 주세요.", 15f, Palette.MUTED),
            label(shown, 44f, bold = true).apply {
                gravity = Gravity.CENTER; letterSpacing = 0.12f; typeface = android.graphics.Typeface.MONOSPACE
                setPadding(0, dp(18f), 0, dp(18f)); background = rounded(Palette.BG, dp(16f).toFloat())
            },
            label("같으면 양쪽에서 모두 승인합니다. 한 번 페어링하면 다음부터는 묻지 않습니다.", 13f, Palette.MUTED)
                .apply { setLineSpacing(dp(2f).toFloat(), 1f) },
        ), listOf(
            DialogAction("취소") { if (c.isActive) c.resume(false) },
            DialogAction("코드가 같음", main = true) { if (c.isActive) c.resume(true) },
        ), onDismiss = { if (c.isActive) c.resume(false) }, cancelable = false)
        c.invokeOnCancellation { pairDialog?.dismiss() }
    }
    override fun onStop() { session?.close(); if (!isFinishing) finish(); super.onStop() }

    /**
     * Debug builds only: `adb shell am broadcast -a com.androidmac.client.DEBUG_ORIENTATION --es o portrait`
     * (or landscape, or user) turns the screen without touching the tablet's rotation settings, for trials.
     */
    private val debugOrientation = object : android.content.BroadcastReceiver() {
        override fun onReceive(c: android.content.Context, i: android.content.Intent) {
            requestedOrientation = when (i.getStringExtra("o")) {
                "portrait" -> android.content.pm.ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
                "landscape" -> android.content.pm.ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE
                else -> android.content.pm.ActivityInfo.SCREEN_ORIENTATION_FULL_USER
            }
        }
    }
    private val debuggable get() = applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE != 0
    override fun onStart() {
        super.onStart()
        if (debuggable) registerReceiver(debugOrientation, android.content.IntentFilter("com.androidmac.client.DEBUG_ORIENTATION"), RECEIVER_EXPORTED)
    }
    override fun onDestroy() {
        if (debuggable) runCatching { unregisterReceiver(debugOrientation) }
        session?.close(); super.onDestroy()
    }

    private inner class PadView : View(this@DisplayActivity) {
        var area: Rect? = null
        private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.rgb(59, 72, 93); strokeWidth = 2f; style = Paint.Style.STROKE }
        override fun onDraw(canvas: Canvas) {
            area?.let { canvas.drawColor(Color.rgb(10, 13, 19)); canvas.drawRect(it.x + 1, it.y + 1, it.x + it.width - 1, it.y + it.height - 1, paint) }
        }
        @SuppressLint("ClickableViewAccessibility")
        override fun onTouchEvent(event: MotionEvent): Boolean {
            requestUnbufferedDispatch(event)
            val s = session ?: return false
            val handled = s.pen.onEvent(event) || (s.finger.enabled && s.finger.onEvent(event))
            if (session?.pen?.contact != true) layoutConfig()
            return handled
        }
    }
}
