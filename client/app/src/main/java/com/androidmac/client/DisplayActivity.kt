package com.androidmac.client

import android.annotation.SuppressLint
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.os.Bundle
import android.view.*
import android.widget.Button
import android.widget.FrameLayout
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.doOnLayout
import com.androidmac.client.protocol.DisplayConfig
import com.androidmac.client.protocol.Rect
import com.androidmac.client.service.DisplaySession
import com.androidmac.client.ui.*
import com.androidmac.client.video.AlignControl
import com.androidmac.client.video.PresentPolicy
import kotlinx.coroutines.suspendCancellableCoroutine
import org.json.JSONArray
import org.json.JSONObject
import kotlin.coroutines.resume
import kotlin.math.roundToInt

class DisplayActivity : AppCompatActivity(), DisplaySession.Listener {
    private lateinit var root: FrameLayout
    private lateinit var surface: SurfaceView
    private lateinit var statusCard: StatusCard
    private var live = false // a screen or the pen area is up: later notes are shown small, not as "connecting"
    private lateinit var floating: com.androidmac.client.ui.FloatingPanel
    private var stylusToOverlay = false
    private lateinit var pad: PadView
    private var session: DisplaySession? = null
    private var config: DisplayConfig? = null
    private var started = false
    private var failure = false
    private lateinit var settings: ClientSettings

    /**
     * SurfaceFlinger drops the panel to 30 Hz after 250 ms without a new buffer (its idle timer), even with
     * the SurfaceView's 120 Hz frame-rate vote; DisplayManager keeps reporting 120. A still Mac screen sends
     * no frames, so the next motion would start at 30 Hz. While video is shown, a 1×1 px view in the corner
     * (alpha 1/255, drawn in the app window, not over the video layer) is redrawn every [PANEL_TICK_MS] so the
     * window posts a buffer and the timer restarts. False restores the old behaviour.
     */
    private companion object {
        const val KEEP_PANEL_RATE = true
        const val PANEL_TICK_MS = 160L
        const val RING_IN_MS = 180L
    }
    private lateinit var panelTick: View
    private var tickOn = false
    private var tickRunning = false
    private val tick = object : Runnable {
        override fun run() {
            if (!tickRunning) return
            tickOn = !tickOn // a real pixel change, so the draw is not skipped as empty
            panelTick.setBackgroundColor(Color.argb(if (tickOn) 2 else 1, 0, 0, 0))
            root.postDelayed(this, PANEL_TICK_MS)
        }
    }
    private fun setPanelTick(on: Boolean) {
        val want = on && KEEP_PANEL_RATE
        if (want == tickRunning) return
        tickRunning = want
        root.removeCallbacks(tick)
        if (want) root.postDelayed(tick, PANEL_TICK_MS)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        settings = ClientSettings(this)
        requestedOrientation = settings.requestedOrientation
        root = FrameLayout(this).apply { setBackgroundColor(Color.BLACK) }
        surface = SurfaceView(this)
        root.addView(surface, FrameLayout.LayoutParams(-1, -1))
        pad = PadView(); root.addView(pad, FrameLayout.LayoutParams(-1, -1))
        panelTick = View(this).apply { setBackgroundColor(Color.argb(1, 0, 0, 0)) }
        root.addView(panelTick, FrameLayout.LayoutParams(1, 1, Gravity.TOP or Gravity.START))
        // Shown only until the screen is up and on failure; while video runs it would cover the Mac's menu bar.
        val macName = intent.getStringExtra("name")?.ifEmpty { null } ?: intent.getStringExtra("host") ?: "MacTab"
        statusCard = StatusCard(this) { session?.close(); finish() }.apply {
            setTitle(macName); show("연결 준비 중", StatusCard.Mode.PROGRESS)
        }
        root.addView(statusCard, FrameLayout.LayoutParams(-2, -2, Gravity.CENTER))
        floating = com.androidmac.client.ui.FloatingPanel(this, settings) { session?.close(); finish() }.apply {
            setTitle(macName)
        }
        root.addView(floating, FrameLayout.LayoutParams(-1, -1))
        setContentView(root)
        // The decor view exists only after setContentView; insetsController crashed before it on One UI.
        window.insetsController?.apply {
            hide(WindowInsets.Type.systemBars()); systemBarsBehavior = WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        }
        root.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ ->
            if (root.width > 0) session?.setOrientation(root.height > root.width)
            if (config != null) { if (session?.pen?.contact != true) layoutConfig() else layoutDeferred = true }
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
    private val padLocation = IntArray(2)
    private fun routeStylus(event: MotionEvent, touch: Boolean) {
        if (touch) pad.requestUnbufferedDispatch(event)
        val local = MotionEvent.obtain(event)
        pad.getLocationInWindow(padLocation)
        local.offsetLocation(-padLocation[0].toFloat(), -padLocation[1].toFloat())
        val s = session
        s?.finger?.cancel() // the pen takes over from a finger gesture
        try { if (s != null) s.batchInput { s.pen.onEvent(local) } } finally { local.recycle() }
        // Only a layout skipped during a stroke is applied here, not one per hover event (each redrew the pad).
        if (layoutDeferred && s?.pen?.contact != true) layoutConfig()
    }
    /** A layout change arrived while the pen touched; apply it once the stroke ends. */
    private var layoutDeferred = false
    override fun info(info: com.androidmac.client.ui.LinkInfo) = floating.update(info)
    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        // A pen touching down on the floating control, or on the status card's button, operates it for that whole
        // gesture instead of the Mac.
        if (event.actionMasked == MotionEvent.ACTION_DOWN) stylusToOverlay = isStylus(event) && (statusCard.hits(event.x, event.y) ||
            IntArray(2).also { floating.getLocationInWindow(it) }.let { floating.hits(event.x - it[0], event.y - it[1]) })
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
        // Hover moves are batched to vsync like touch moves (InputConsumer batches HOVER_MOVE), and the
        // per-event requestUnbufferedDispatch(MotionEvent) covers touch streams only, until ACTION_UP.
        // The source-class form persists and is checked per pending batch (ViewRootImpl
        // onBatchedInputEventPending: source & mUnbufferedInputSource). Parents only propagate the
        // POINTER class bit, so this unbuffers every pointer source (stylus hover included, fingers too,
        // which the pad already unbuffers per touch). SOURCE_STYLUS would act the same; the annotated
        // parameter takes a source class. Called here, attached, because before Android 14 an unattached
        // view ignores it.
        pad.requestUnbufferedDispatch(InputDevice.SOURCE_CLASS_POINTER)
        session = DisplaySession(this, this).also {
            it.finger.onHold = { pad.held() }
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
        setPanelTick(config.hasVideo)
        // Apply layout before declaring ready so input and visible content use the same rectangle.
        suspendCancellableCoroutine<Unit> { c -> root.doOnLayout { if (c.isActive) c.resume(Unit) } }
        return surface.holder.surface
    }
    private fun layoutConfig() {
        val c = config ?: return
        if (root.width <= 0 || root.height <= 0) return
        layoutDeferred = false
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
        val area = if (c.hasVideo) null else inputRect
        if (pad.area != area) { pad.area = area; pad.invalidate() }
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
        floating.setMessage(text)
        if (text == "화면 연결됨" || text.startsWith("펜 타블렛")) live = true
        // Over running video the card stays away (it would cover the Mac's menu bar); the panel has the note.
        if (text == "화면 연결됨") statusCard.visibility = View.GONE
        else if (!live || statusCard.visibility == View.VISIBLE) statusCard.show(text, if (live) StatusCard.Mode.HINT else StatusCard.Mode.PROGRESS)
    }
    override fun reconnect(why: String) {
        setPanelTick(false)
        if (isFinishing) return
        live = false; statusCard.show(why, StatusCard.Mode.PROGRESS)
        // The old session's sockets close first; the Mac waits for it before serving the new one.
        root.postDelayed({ if (!isFinishing && !failure) { session = null; started = false; startSession() } }, 300)
    }
    override fun failed(message: String) {
        setPanelTick(false)
        failure = true; statusCard.show("연결 종료 · $message", StatusCard.Mode.FAILED)
        floating.setMessage("연결 종료 · $message", failed = true)
        pairDialog?.dismiss()
    }
    private var pairDialog: androidx.appcompat.app.AlertDialog? = null
    override suspend fun confirmPairing(code: String): Boolean = suspendCancellableCoroutine { c ->
        pairDialog = cardDialog("맥과 페어링", listOf(
            label("맥에 표시된 코드와 같은지 확인해 주세요.", 15f, Palette.MUTED),
            pairingCode(code),
            label("같으면 양쪽에서 모두 승인합니다. 한 번 페어링하면 다음부터는 묻지 않습니다.", 13f, Palette.MUTED)
                .apply { setLineSpacing(dp(2f).toFloat(), 1f) },
        ), listOf(
            DialogAction("취소") { if (c.isActive) c.resume(false) },
            DialogAction("코드가 같음", main = true) { if (c.isActive) c.resume(true) },
        ), onDismiss = { if (c.isActive) c.resume(false) }, cancelable = false)
        c.invokeOnCancellation { pairDialog?.dismiss() }
    }
    override fun onStop() { setPanelTick(false); session?.close(); if (!isFinishing) finish(); super.onStop() }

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
        DebugAlign.register(this)
        if (debuggable) registerReceiver(debugOrientation, android.content.IntentFilter("com.androidmac.client.DEBUG_ORIENTATION"), RECEIVER_EXPORTED)
    }
    override fun onDestroy() {
        if (debuggable) runCatching { unregisterReceiver(debugOrientation) }
        session?.close(); super.onDestroy()
    }

    private inner class PadView : View(this@DisplayActivity) {
        var area: Rect? = null
        private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.rgb(70, 70, 74); strokeWidth = 2f; style = Paint.Style.STROKE }
        /** The hold ring: drawn under the finger from the hold until it lifts, growing in over [RING_IN_MS]. */
        private val ringPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.WHITE; style = Paint.Style.STROKE }
        private val ringFill = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.argb(40, 255, 255, 255) }
        private var ringSince = 0L
        private var ringShown = false
        fun held() {
            ringSince = android.os.SystemClock.uptimeMillis(); ringShown = true
            performHapticFeedback(android.view.HapticFeedbackConstants.LONG_PRESS)
            postInvalidateOnAnimation()
        }
        override fun onDraw(canvas: Canvas) {
            area?.let { canvas.drawColor(Color.rgb(8, 8, 9)); canvas.drawRect(it.x + 1, it.y + 1, it.x + it.width - 1, it.y + it.height - 1, paint) }
            val p = session?.finger?.holdPoint
            ringShown = p != null
            if (p == null) return
            val t = ((android.os.SystemClock.uptimeMillis() - ringSince) / RING_IN_MS.toFloat()).coerceIn(0f, 1f)
            val e = 1f - (1f - t) * (1f - t) * (1f - t) // ease out
            val r = resources.displayMetrics.density * (20f + 8f * e)
            ringPaint.strokeWidth = resources.displayMetrics.density * 2f
            ringPaint.alpha = (200 * e).toInt(); ringFill.alpha = (40 * e).toInt()
            canvas.drawCircle(p.first, p.second, r, ringFill)
            canvas.drawCircle(p.first, p.second, r, ringPaint)
            if (t < 1f) postInvalidateOnAnimation()
        }
        @SuppressLint("ClickableViewAccessibility")
        override fun onTouchEvent(event: MotionEvent): Boolean {
            requestUnbufferedDispatch(event)
            val s = session ?: return false
            var handled = false
            s.batchInput { handled = s.pen.onEvent(event) || (s.finger.enabled && s.finger.onEvent(event)) }
            if (ringShown || s.finger.holdPoint != null) invalidate()
            if (layoutDeferred && s.pen.contact != true) layoutConfig()
            return handled
        }
    }
}

/**
 * Debug builds only, process-wide (registered once from either activity, kept for the process's life):
 * `adb shell am broadcast -a com.androidmac.client.DEBUG_ALIGN -p com.androidmac.client --es mode cycle`
 * cycles the present policy immediate → paced L 16.7 → 20.8 → 25.0 ms → immediate … every
 * [AlignControl.CYCLE_SECONDS] s ([PresentPolicy.CYCLE]); `--es mode 0` (or the older alignment 1, 2)
 * stops cycling and fixes that mode; `--es pace 20.8` stops cycling and fixes pacing with L in ms
 * (`--es pace off` = immediate). The `perf` log line shows `align <0|1|2|paceL> cycle on|off`.
 * `--es frames on` / `--es frames off` turns the per-frame timing log (tag `MacTabFrames`,
 * [com.androidmac.client.video.FrameRecorder]) on or off.
 */
object DebugAlign {
    private var registered = false
    fun register(context: android.content.Context) {
        val app = context.applicationContext
        if (registered || app.applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE == 0) return
        registered = true
        app.registerReceiver(object : android.content.BroadcastReceiver() {
            override fun onReceive(c: android.content.Context, i: android.content.Intent) {
                i.getStringExtra("frames")?.let { f ->
                    when (f) {
                        "on" -> com.androidmac.client.video.FrameRecorder.enabled = true
                        "off" -> com.androidmac.client.video.FrameRecorder.enabled = false
                        else -> { android.util.Log.w("MacTab", "frame log: unknown value $f"); return }
                    }
                    android.util.Log.i("MacTab", "frame log: $f (tag MacTabFrames, once a second)")
                    if (i.getStringExtra("mode") == null && i.getStringExtra("pace") == null) return
                }
                when (val m = i.getStringExtra("mode")) {
                    "cycle" -> AlignControl.cycling = true
                    "0", "1", "2" -> { AlignControl.cycling = false; AlignControl.fixed = PresentPolicy(align = m.toInt()) }
                    null -> {
                        val p = i.getStringExtra("pace")
                        val ms = if (p == "off") 0.0 else p?.toDoubleOrNull()
                        if (ms == null || ms < 0 || ms > 200) { android.util.Log.w("MacTab", "align control: unknown pace $p"); return }
                        AlignControl.cycling = false
                        AlignControl.fixed = if (ms == 0.0) PresentPolicy.IMMEDIATE else PresentPolicy.paced(kotlin.math.round(ms * 1000).toLong())
                    }
                    else -> { android.util.Log.w("MacTab", "align control: unknown mode $m"); return }
                }
                android.util.Log.i("MacTab", "align control: ${if (AlignControl.cycling) "cycle" else AlignControl.fixed.label} (applied at the next stats second)")
            }
        }, android.content.IntentFilter("com.androidmac.client.DEBUG_ALIGN"), android.content.Context.RECEIVER_EXPORTED)
    }
}
