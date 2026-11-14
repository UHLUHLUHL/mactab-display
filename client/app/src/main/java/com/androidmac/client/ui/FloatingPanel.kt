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
 * side edge and remembers where), tap to open a card with the link's state, three key numbers, the last minute
 * of delay as a line, button opacity, the full measurements folded away, and disconnect.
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
    private val live = LinearLayout(context) // the numbers and the chart: shown once the stream runs
    private val latency = Metric("왕복 지연", "ms"); private val fps = Metric("화면 표시", "fps"); private val loss = Metric("손실 패킷", "")
    private val spark = Spark()
    private val peak = context.label("", 12f, Palette.MUTED).tabular()
    private val details = LinearLayout(context)
    private val frames = detail("표시 / 수신"); private val panelRate = detail("패널")
    private val arrival = detail("캡처 → 수신 p50 / p95"); private val decode = detail("디코드 p50")
    private val late = detail("늦은 프레임"); private val battery = detail("배터리")
    private val thermal = context.label("", 13f, Palette.AMBER)
    private val detailsChevron = context.icon(com.androidmac.client.R.drawable.ic_expand, Palette.MUTED, 20f)
    private var expanded = false

    /** A large light number with its unit on the same baseline, over a caption. */
    private inner class Metric(caption: String, unit: String) : LinearLayout(context) {
        val value = context.label("–", 30f).weight(Weight.LIGHT).tabular()
        init {
            orientation = VERTICAL
            addView(LinearLayout(context).apply { // horizontal: its text children share a baseline
                orientation = HORIZONTAL
                addView(value)
                if (unit.isNotEmpty()) addView(context.label(unit, 12f, Palette.MUTED), LinearLayout.LayoutParams(-2, -2).apply { marginStart = dp(3f) })
            })
            addView(context.label(caption, 12f, Palette.MUTED))
        }
    }

    /** One row of the folded measurements: [key] on the left, the returned value label on the right. */
    private fun detail(key: String) = context.label("–", 13f).tabular().also { value ->
        details.addView(LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL; setPadding(0, dp(5f), 0, dp(5f))
            addView(context.label(key, 13f, Palette.MUTED), LinearLayout.LayoutParams(0, -2, 1f))
            addView(value)
        }, LinearLayout.LayoutParams(-1, -2)) // full width, so the value sits at the right edge
    }

    /** The last minute of round-trip delay, newest at the right: a line over a fading fill, scaled to its peak. */
    private inner class Spark : View(context) {
        private val values = ArrayDeque<Float>()
        private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            style = Paint.Style.STROKE; strokeWidth = 1.5f * dp; color = Palette.TEXT; strokeJoin = Paint.Join.ROUND; strokeCap = Paint.Cap.ROUND
        }
        private val area = Paint(Paint.ANTI_ALIAS_FLAG)
        private val tip = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Palette.TEXT }
        private val path = android.graphics.Path(); private val under = android.graphics.Path()

        fun add(v: Float): Float { // returns the peak of what is shown
            values.addLast(v); if (values.size > SPARK_SECONDS) values.removeFirst()
            invalidate()
            return values.max()
        }

        override fun onSizeChanged(w: Int, h: Int, ow: Int, oh: Int) {
            area.shader = android.graphics.LinearGradient(0f, 0f, 0f, h.toFloat(), withAlpha(Palette.TEXT, 46), withAlpha(Palette.TEXT, 0),
                android.graphics.Shader.TileMode.CLAMP)
        }
        override fun onDraw(c: Canvas) {
            if (values.size < 2) return
            val inset = 3 * dp // room for the tip's dot and the line's width
            val top = maxOf(values.max() * 1.15f, 8f) // at least 8 ms of range, so a steady link draws flat, not noisy
            val step = (width - 2 * inset) / (SPARK_SECONDS - 1)
            fun x(i: Int) = width - inset - (values.size - 1 - i) * step
            fun y(v: Float) = height - inset - (height - 2 * inset) * (v / top)
            path.rewind(); under.rewind()
            values.forEachIndexed { i, v -> if (i == 0) path.moveTo(x(i), y(v)) else path.lineTo(x(i), y(v)) }
            under.addPath(path); under.lineTo(x(values.size - 1), height.toFloat()); under.lineTo(x(0), height.toFloat()); under.close()
            c.drawPath(under, area); c.drawPath(path, stroke)
            c.drawCircle(x(values.size - 1), y(values.last()), 2.5f * dp, tip)
        }
    }

    init {
        clipChildren = false
        addView(bubble, LayoutParams(bubbleSize, bubbleSize))
        panel.apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(20f), dp(12f), dp(12f), dp(18f))
            background = rounded(Color.rgb(12, 12, 13), dp(24f).toFloat(), Palette.LINE, hairline())
            elevation = dp(12f).toFloat()
            visibility = GONE
            isClickable = true // touches on the panel stay out of the Mac
        }
        dot.background = GradientDrawable().apply { shape = GradientDrawable.OVAL; setColor(Palette.AMBER) }
        title.apply { maxLines = 1; ellipsize = android.text.TextUtils.TruncateAt.END }
        panel.addView(LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
            addView(dot, LinearLayout.LayoutParams(dp(8f), dp(8f)))
            addView(title, LinearLayout.LayoutParams(0, -2, 1f).apply { marginStart = dp(10f) })
            addView(context.iconButton(com.androidmac.client.R.drawable.ic_close, Palette.MUTED, 36f) { setExpanded(false) })
        })
        val body = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL; setPadding(0, 0, dp(8f), 0) }
        panel.addView(body)
        body.addView(subtitle.apply { setLineSpacing(dp(2f).toFloat(), 1f) }, LinearLayout.LayoutParams(-1, -2).apply { marginStart = dp(18f) })

        fun rule() = View(context).apply { setBackgroundColor(Palette.LINE) }
        live.apply {
            orientation = LinearLayout.VERTICAL; visibility = GONE
            addView(LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                listOf(latency, fps, loss).forEachIndexed { i, m ->
                    if (i > 0) addView(rule(), LinearLayout.LayoutParams(hairline(), -1).apply { topMargin = dp(6f); bottomMargin = dp(4f); marginEnd = dp(14f) })
                    addView(m, LinearLayout.LayoutParams(0, -2, 1f))
                }
            }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(18f) })
            addView(LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                addView(context.label("왕복 지연 · 최근 1분", 12f, Palette.MUTED), LinearLayout.LayoutParams(0, -2, 1f))
                addView(peak)
            }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(18f) })
            addView(spark, LinearLayout.LayoutParams(-1, dp(48f)).apply { topMargin = dp(4f) })
        }
        body.addView(live)
        body.addView(rule(), LinearLayout.LayoutParams(-1, hairline()).apply { topMargin = dp(16f) })

        body.addView(context.label("버튼 투명도", 13f, Palette.MUTED), LinearLayout.LayoutParams(-2, -2).apply { topMargin = dp(14f) })
        body.addView(SeekBar(context).apply {
            max = 80; progress = ((settings.overlayAlpha - 0.2f) * 100).roundToInt()
            progressTintList = ColorStateList.valueOf(Palette.TEXT); thumbTintList = ColorStateList.valueOf(Color.WHITE)
            progressBackgroundTintList = ColorStateList.valueOf(Color.rgb(84, 84, 88))
            setPadding(dp(9f), dp(8f), dp(9f), dp(8f)) // 9 dp at the sides: at 4 the thumb was cut at either end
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
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(4f) })
        details.apply {
            orientation = LinearLayout.VERTICAL; visibility = GONE; setPadding(0, 0, 0, dp(6f))
            addView(thermal.apply { visibility = GONE; setPadding(0, dp(5f), 0, dp(5f)); setLineSpacing(dp(2f).toFloat(), 1f) })
        }
        body.addView(details)
        body.addView(context.label("연결 끊기", 15f, Palette.RED, bold = true).apply {
            gravity = Gravity.CENTER; minHeight = dp(44f); isClickable = true
            background = pressable(rounded(withAlpha(Palette.RED, 30), dp(14f).toFloat()))
            setOnClickListener { onDisconnect() }
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(8f) })
        addView(panel, LayoutParams(dp(PANEL_DP), -2))
        applyAlpha()
        addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> place() }
    }

    private fun dp(v: Float) = (v * dp).roundToInt()

    private companion object {
        // Ease in and out (an S curve): a soft start, a quick middle, a soft landing. Durations are guesses to tune by eye.
        val sCurve = android.view.animation.PathInterpolator(0.45f, 0f, 0.2f, 1f)
        const val OPEN_MS = 280L
        const val CLOSE_MS = 220L
        const val PANEL_DP = 340f
        const val SPARK_SECONDS = 60 // one sample a second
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
        subtitle.text = text; live.visibility = GONE; setDot(if (failed) Palette.RED else Palette.AMBER)
        if (expanded) post { place() }
    }

    fun update(i: LinkInfo) {
        fun ms(v: Double?) = v?.let { "%.1f".format(it) } ?: "–"
        subtitle.text = i.stream
        if (live.visibility != VISIBLE) { live.visibility = VISIBLE; setDot(Palette.GREEN); if (expanded) post { place() } }
        latency.value.text = i.rttMs?.let { "${it.roundToInt()}" } ?: "–"
        fps.value.text = "${i.displayFps.roundToInt()}"
        loss.value.text = "${i.lostPackets}"
        loss.value.setTextColor(if (i.lostPackets > 0) Palette.AMBER else Palette.TEXT)
        i.rttMs?.let { peak.text = "최고 ${spark.add(it.toFloat()).roundToInt()} ms" }
        frames.text = "${i.displayFps.roundToInt()} / ${i.receiveFps.roundToInt()} fps"
        panelRate.text = "${i.panelHz.roundToInt()} Hz"
        arrival.text = "${ms(i.arrivalP50Ms)} / ${ms(i.arrivalP95Ms)} ms"
        decode.text = "${ms(i.decodeP50Ms)} ms"
        late.text = "${i.lateFrames}"
        battery.text = i.batteryMa?.let { if (it < 0) "${-it} mA 사용" else "$it mA 충전" } ?: "–"
        val hot = i.thermal >= 3
        if (hot) thermal.text = "태블릿 발열 단계 ${i.thermal}: 성능이 제한될 수 있습니다"
        if (hot != (thermal.visibility == VISIBLE)) { thermal.visibility = if (hot) VISIBLE else GONE; if (expanded) post { place() } }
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
            panel.measure(MeasureSpec.makeMeasureSpec(minOf(dp(PANEL_DP), width), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(height, MeasureSpec.AT_MOST))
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
