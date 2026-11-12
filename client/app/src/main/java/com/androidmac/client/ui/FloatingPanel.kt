package com.androidmac.client.ui

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.view.Gravity
import android.view.MotionEvent
import android.view.View
import android.view.ViewConfiguration
import android.content.res.ColorStateList
import android.graphics.drawable.ColorDrawable
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.SeekBar
import com.androidmac.client.ClientSettings
import kotlin.math.abs
import kotlin.math.roundToInt

/** One second of link health for the panel. Times in ms, null when not measured yet. */
data class LinkInfo(
    val stream: String, val receiveFps: Double, val displayFps: Double, val panelHz: Float,
    val rttMs: Double?, val arrivalP50Ms: Double?, val arrivalP95Ms: Double?, val decodeP50Ms: Double?,
    val lostPackets: Long, val lateFrames: Long, val thermal: Int, val batteryMa: Int? = null,
)

/**
 * Floating control in place of the fixed top overlay, which covered the Mac's menu bar: a small, quiet
 * bubble (it does not change with the link; the numbers are in the panel); drag to move (it snaps to the nearer
 * side edge and remembers where), tap to open a card with the link's state, three key numbers, button opacity,
 * the full measurements folded away, and disconnect.
 */
@SuppressLint("ViewConstructor")
class FloatingPanel(context: Context, private val settings: ClientSettings, private val onDisconnect: () -> Unit) :
    FrameLayout(context) {
    private val dp = resources.displayMetrics.density
    private val bubbleSize = (40 * dp).roundToInt()
    private val margin = (12 * dp).roundToInt()
    private val bubble = Bubble()
    private val panel = LinearLayout(context)
    private val dot = View(context)
    private val title = context.label("MacTab", 17f, bold = true)
    private val subtitle = context.label("연결 준비 중", 13f, Palette.MUTED)
    private val tiles = LinearLayout(context)
    private val latency = Tile("지연"); private val fps = Tile("fps"); private val loss = Tile("손실")
    private val details = context.label("", 13f, Palette.MUTED)
    private val detailsChevron = context.icon(com.androidmac.client.R.drawable.ic_expand, Palette.MUTED, 20f)
    private var expanded = false

    /** A number over its caption. */
    private inner class Tile(caption: String) : LinearLayout(context) {
        val value = context.label("–", 22f, bold = true)
        init {
            orientation = VERTICAL
            setPadding(dp(14f), dp(10f), dp(10f), dp(10f)); background = rounded(Palette.RAISED, dp(12f).toFloat())
            addView(value); addView(context.label(caption, 12f, Palette.MUTED))
        }
    }

    init {
        clipChildren = false
        addView(bubble, LayoutParams(bubbleSize, bubbleSize))
        val pad = dp(18f)
        panel.apply {
            orientation = LinearLayout.VERTICAL
            setPadding(pad, dp(14f), dp(10f), dp(14f))
            background = rounded(Palette.SURFACE, dp(20f).toFloat(), Palette.LINE, maxOf(1, dp(1f)))
            elevation = dp(12f).toFloat()
            visibility = GONE
            isClickable = true // touches on the panel stay out of the Mac
        }
        dot.background = GradientDrawable().apply { shape = GradientDrawable.OVAL; setColor(Palette.AMBER) }
        title.apply { maxLines = 1; ellipsize = android.text.TextUtils.TruncateAt.END }
        panel.addView(LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
            addView(dot, LinearLayout.LayoutParams(dp(9f), dp(9f)))
            addView(title, LinearLayout.LayoutParams(0, -2, 1f).apply { marginStart = dp(9f) })
            addView(context.iconButton(com.androidmac.client.R.drawable.ic_close, Palette.MUTED, 36f) { setExpanded(false) })
        })
        val body = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL; setPadding(0, 0, dp(8f), 0) }
        panel.addView(body)
        body.addView(subtitle.apply { setLineSpacing(dp(2f).toFloat(), 1f) }, LinearLayout.LayoutParams(-1, -2).apply { marginStart = dp(18f) })
        tiles.apply {
            orientation = LinearLayout.HORIZONTAL; visibility = GONE
            listOf(latency, fps, loss).forEachIndexed { i, t ->
                addView(t, LinearLayout.LayoutParams(0, -2, 1f).apply { if (i > 0) marginStart = dp(8f) })
            }
        }
        body.addView(tiles, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(14f) })
        body.addView(context.label("버튼 투명도", 13f, Palette.MUTED), LinearLayout.LayoutParams(-2, -2).apply { topMargin = dp(16f) })
        body.addView(SeekBar(context).apply {
            max = 80; progress = ((settings.overlayAlpha - 0.2f) * 100).roundToInt()
            progressTintList = ColorStateList.valueOf(Palette.ACCENT); thumbTintList = ColorStateList.valueOf(Color.WHITE)
            progressBackgroundTintList = ColorStateList.valueOf(Color.rgb(90, 102, 124))
            setPadding(dp(4f), dp(8f), dp(4f), dp(8f))
            setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
                override fun onProgressChanged(s: SeekBar?, p: Int, fromUser: Boolean) {
                    settings.overlayAlpha = 0.2f + p / 100f; applyAlpha()
                }
                override fun onStartTrackingTouch(s: SeekBar?) = Unit
                override fun onStopTrackingTouch(s: SeekBar?) = Unit
            })
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(2f) })
        body.addView(LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
            setPadding(0, dp(8f), 0, dp(8f)); isClickable = true
            background = pressable(ColorDrawable(Color.TRANSPARENT), rounded(Color.WHITE, dp(8f).toFloat()))
            addView(context.label("자세한 측정값", 14f, Palette.TEXT), LinearLayout.LayoutParams(0, -2, 1f))
            addView(detailsChevron)
            setOnClickListener {
                val open = details.visibility != VISIBLE
                details.visibility = if (open) VISIBLE else GONE
                detailsChevron.animate().rotation(if (open) 180f else 0f).setDuration(160).start()
                post { place() }
            }
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(6f) })
        body.addView(details.apply { visibility = GONE; setLineSpacing(dp(3f).toFloat(), 1f); setPadding(0, 0, 0, dp(6f)) })
        body.addView(context.label("연결 끊기", 15f, Palette.RED, bold = true).apply {
            gravity = Gravity.CENTER; minHeight = dp(44f); isClickable = true
            background = pressable(rounded(withAlpha(Palette.RED, 30), dp(12f).toFloat()))
            setOnClickListener { onDisconnect() }
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(8f) })
        addView(panel, LayoutParams(dp(320f), -2))
        applyAlpha()
        addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> place() }
    }

    private fun dp(v: Float) = (v * dp).roundToInt()

    private companion object {
        // Ease in and out (an S curve): a soft start, a quick middle, a soft landing. Durations are guesses to tune by eye.
        val sCurve = android.view.animation.PathInterpolator(0.45f, 0f, 0.2f, 1f)
        const val OPEN_MS = 280L
        const val CLOSE_MS = 220L
    }

    /** Whether ([px], [py]) in this view's coordinates is on the bubble or the open panel. */
    fun hits(px: Float, py: Float): Boolean {
        // x/y include the translation that place() and dragging set; left/top stay at the layout origin.
        fun View.has() = visibility == VISIBLE && px >= x && px < x + width && py >= y && py < y + height
        return bubble.has() || panel.has()
    }

    fun setTitle(text: String) { title.text = text }

    /** Before the stream runs: connection steps, or the failure in red. */
    fun setMessage(text: String, failed: Boolean = false) {
        subtitle.text = text; tiles.visibility = GONE; setDot(if (failed) Palette.RED else Palette.AMBER)
        if (expanded) post { place() }
    }

    fun update(i: LinkInfo) {
        fun ms(v: Double?) = v?.let { "%.1f ms".format(it) } ?: "측정 중"
        subtitle.text = i.stream
        if (tiles.visibility != VISIBLE) { tiles.visibility = VISIBLE; setDot(Palette.GREEN); if (expanded) post { place() } }
        latency.value.text = i.rttMs?.let { "${it.roundToInt()}" } ?: "–"
        fps.value.text = "${i.displayFps.roundToInt()}"
        loss.value.text = "${i.lostPackets}"
        loss.value.setTextColor(if (i.lostPackets > 0) Palette.AMBER else Palette.TEXT)
        details.text = buildString {
            appendLine("표시 ${i.displayFps.roundToInt()} fps · 수신 ${i.receiveFps.roundToInt()} fps · 패널 ${i.panelHz.roundToInt()} Hz")
            appendLine("왕복 지연(RTT) ${ms(i.rttMs)}")
            appendLine("맥 캡처 → 수신 p50 ${ms(i.arrivalP50Ms)} · p95 ${ms(i.arrivalP95Ms)}")
            appendLine("디코드 p50 ${ms(i.decodeP50Ms)}")
            append("손실 패킷 ${i.lostPackets} · 늦은 프레임 ${i.lateFrames}")
            i.batteryMa?.let { append("\n배터리 전류 ${if (it < 0) "${-it} mA 사용" else "$it mA 충전"}") }
            if (i.thermal >= 3) append("\n태블릿 발열 단계 ${i.thermal}: 성능이 제한될 수 있습니다")
        }
    }

    private fun setDot(color: Int) { (dot.background as GradientDrawable).setColor(color) }

    // The slider fades only the bubble: the open panel stays solid so its numbers read over any screen.
    private fun applyAlpha() { if (!expanded) bubble.alpha = settings.overlayAlpha }

    /**
     * The panel grows out of the bubble and the bubble fades into it; closing reverses both. Only scale and
     * opacity move, so nothing is laid out again mid-flight. Durations scale with the system animation setting.
     */
    private fun setExpanded(on: Boolean) {
        if (expanded == on) return
        expanded = on
        panel.animate().cancel(); bubble.animate().cancel()
        if (on) {
            if (panel.visibility != VISIBLE) { panel.alpha = 0f; panel.scaleX = 0.3f; panel.scaleY = 0.3f }
            panel.visibility = VISIBLE
            place()
            panel.animate().alpha(1f).scaleX(1f).scaleY(1f).setStartDelay(0).setDuration(OPEN_MS).setInterpolator(sCurve).start()
            bubble.animate().alpha(0f).scaleX(0.5f).scaleY(0.5f).setStartDelay(0).setDuration(OPEN_MS / 2).setInterpolator(sCurve)
                .withEndAction { bubble.visibility = INVISIBLE }.start()
        } else {
            bubble.visibility = VISIBLE
            panel.animate().alpha(0f).scaleX(0.3f).scaleY(0.3f).setStartDelay(0).setDuration(CLOSE_MS).setInterpolator(sCurve)
                .withEndAction { panel.visibility = GONE }.start()
            bubble.animate().alpha(settings.overlayAlpha).scaleX(1f).scaleY(1f).setStartDelay(CLOSE_MS / 3).setDuration(CLOSE_MS)
                .setInterpolator(sCurve).start()
        }
    }

    /** Bubble at its saved side and height; the open panel covers it, anchored at the bubble's corner. */
    private fun place() {
        if (width == 0) return
        val right = settings.bubbleRight
        val bx = if (right) width - bubbleSize - margin else margin
        val by = ((height - bubbleSize) * settings.bubbleY).roundToInt().coerceIn(margin, maxOf(margin, height - bubbleSize - margin))
        bubble.x = bx.toFloat(); bubble.y = by.toFloat()
        if (expanded) {
            panel.measure(MeasureSpec.makeMeasureSpec(minOf(dp(320f), width), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(height, MeasureSpec.AT_MOST))
            val pw = panel.measuredWidth; val ph = panel.measuredHeight
            panel.x = (if (right) bx + bubbleSize - pw else bx).toFloat().coerceIn(0f, (width - pw).toFloat().coerceAtLeast(0f))
            panel.y = by.toFloat().coerceIn(0f, (height - ph).toFloat().coerceAtLeast(0f))
            // Grow from the bubble's centre.
            panel.pivotX = bx + bubbleSize / 2f - panel.x; panel.pivotY = by + bubbleSize / 2f - panel.y
        }
    }

    /** A quiet handle: grey disc, thin edge and three dots. It never changes with the link; numbers are in the panel. */
    private inner class Bubble : View(context) {
        private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.argb(150, 40, 42, 46) }
        private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            style = Paint.Style.STROKE; strokeWidth = 1 * dp; color = Color.argb(70, 255, 255, 255)
        }
        private val dot = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.argb(200, 230, 232, 236) }
        private val slop = ViewConfiguration.get(context).scaledTouchSlop
        private var downX = 0f; private var downY = 0f; private var startX = 0f; private var startY = 0f
        private var dragging = false

        override fun onDraw(c: Canvas) {
            val r = width / 2f
            c.drawCircle(r, r, r - stroke.strokeWidth, fill)
            c.drawCircle(r, r, r - stroke.strokeWidth, stroke)
            val gap = 7 * dp
            for (k in -1..1) c.drawCircle(r + k * gap, r, 2 * dp, dot)
        }

        @SuppressLint("ClickableViewAccessibility")
        override fun onTouchEvent(e: MotionEvent): Boolean {
            when (e.actionMasked) {
                MotionEvent.ACTION_DOWN -> { downX = e.rawX; downY = e.rawY; startX = x; startY = y; dragging = false }
                MotionEvent.ACTION_MOVE -> {
                    if (!dragging && (abs(e.rawX - downX) > slop || abs(e.rawY - downY) > slop)) { dragging = true; setExpanded(false) }
                    if (dragging) { x = startX + e.rawX - downX; y = startY + e.rawY - downY }
                }
                MotionEvent.ACTION_UP -> {
                    if (dragging) {
                        val parent = this@FloatingPanel
                        settings.bubbleRight = x + width / 2f > parent.width / 2f
                        settings.bubbleY = (y / (parent.height - height).coerceAtLeast(1)).coerceIn(0f, 1f)
                        place()
                    } else setExpanded(!expanded)
                }
                MotionEvent.ACTION_CANCEL -> if (dragging) place()
            }
            return true
        }
    }
}
