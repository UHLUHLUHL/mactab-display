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
import android.widget.Button
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.SeekBar
import android.widget.TextView
import com.androidmac.client.ClientSettings
import kotlin.math.abs
import kotlin.math.roundToInt

/** One second of link health for the panel. Times in ms, null when not measured yet. */
data class LinkInfo(
    val stream: String, val receiveFps: Double, val displayFps: Double, val panelHz: Float,
    val rttMs: Double?, val arrivalP50Ms: Double?, val arrivalP95Ms: Double?, val decodeP50Ms: Double?,
    val lostPackets: Long, val lateFrames: Long, val thermal: Int,
)

/**
 * Floating control in place of the fixed top overlay, which covered the Mac's menu bar: a small bubble
 * that shows the displayed fps and, by its ring colour, the delay; drag to move (it snaps to the nearer
 * side edge and remembers where), tap to open a panel with link details, opacity and disconnect.
 */
@SuppressLint("ViewConstructor")
class FloatingPanel(context: Context, private val settings: ClientSettings, private val onDisconnect: () -> Unit) :
    FrameLayout(context) {
    private val dp = resources.displayMetrics.density
    private val bubbleSize = (56 * dp).roundToInt()
    private val margin = (12 * dp).roundToInt()
    private val bubble = Bubble()
    private val panel = LinearLayout(context)
    private val details = TextView(context)
    private val title = TextView(context)
    private var expanded = false

    init {
        clipChildren = false
        addView(bubble, LayoutParams(bubbleSize, bubbleSize))
        panel.apply {
            orientation = LinearLayout.VERTICAL
            setPadding((18 * dp).roundToInt(), (14 * dp).roundToInt(), (18 * dp).roundToInt(), (14 * dp).roundToInt())
            background = GradientDrawable().apply { cornerRadius = 18 * dp; setColor(Color.argb(235, 22, 26, 34)) }
            visibility = GONE
            isClickable = true // touches on the panel stay out of the Mac
        }
        title.apply { setTextColor(Color.WHITE); textSize = 16f; typeface = Typeface.DEFAULT_BOLD; text = "MacTab" }
        details.apply { setTextColor(Color.rgb(200, 206, 216)); textSize = 13f; setLineSpacing(4 * dp, 1f); text = "연결 준비 중" }
        panel.addView(title)
        panel.addView(details, LinearLayout.LayoutParams(-1, -2).apply { topMargin = (8 * dp).roundToInt() })
        panel.addView(TextView(context).apply { text = "투명도"; setTextColor(Color.GRAY); textSize = 12f; setPadding(0, (12 * dp).roundToInt(), 0, 0) })
        panel.addView(SeekBar(context).apply {
            max = 80; progress = ((settings.overlayAlpha - 0.2f) * 100).roundToInt()
            setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
                override fun onProgressChanged(s: SeekBar?, p: Int, fromUser: Boolean) {
                    settings.overlayAlpha = 0.2f + p / 100f; applyAlpha()
                }
                override fun onStartTrackingTouch(s: SeekBar?) = Unit
                override fun onStopTrackingTouch(s: SeekBar?) = Unit
            })
        }, LinearLayout.LayoutParams((240 * dp).roundToInt(), -2))
        panel.addView(LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.END
            addView(Button(context).apply { text = "닫기"; setOnClickListener { setExpanded(false) } })
            addView(Button(context).apply { text = "연결 종료"; setOnClickListener { onDisconnect() } })
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = (6 * dp).roundToInt() })
        addView(panel, LayoutParams(-2, -2))
        applyAlpha()
        addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> place() }
    }

    /** Whether ([px], [py]) in this view's coordinates is on the bubble or the open panel. */
    fun hits(px: Float, py: Float): Boolean {
        // x/y include the translation that place() and dragging set; left/top stay at the layout origin.
        fun View.has() = visibility == VISIBLE && px >= x && px < x + width && py >= y && py < y + height
        return bubble.has() || panel.has()
    }

    fun setTitle(text: String) { title.text = text }

    /** Before the stream runs: connection steps or the failure. */
    fun setMessage(text: String) { details.text = text; bubble.label = "…"; bubble.ring = Color.GRAY; bubble.invalidate() }

    fun update(i: LinkInfo) {
        fun ms(v: Double?) = v?.let { "%.1f ms".format(it) } ?: "측정 중"
        details.text = buildString {
            appendLine(i.stream)
            appendLine("표시 ${i.displayFps.roundToInt()} fps · 수신 ${i.receiveFps.roundToInt()} fps · 패널 ${i.panelHz.roundToInt()} Hz")
            appendLine("왕복 지연(RTT) ${ms(i.rttMs)}")
            appendLine("맥 캡처 → 수신 p50 ${ms(i.arrivalP50Ms)} · p95 ${ms(i.arrivalP95Ms)}")
            appendLine("디코드 p50 ${ms(i.decodeP50Ms)}")
            append("손실 패킷 ${i.lostPackets} · 늦은 프레임 ${i.lateFrames}")
            if (i.thermal >= 3) append("\n태블릿 발열 단계 ${i.thermal}: 성능이 제한될 수 있습니다")
        }
        bubble.label = i.displayFps.roundToInt().toString()
        val p95 = i.arrivalP95Ms
        bubble.ring = when {
            p95 == null -> Color.GRAY
            p95 < 40 -> Color.rgb(80, 200, 120)
            p95 < 100 -> Color.rgb(240, 190, 60)
            else -> Color.rgb(235, 80, 80)
        }
        bubble.invalidate()
    }

    private fun applyAlpha() { bubble.alpha = settings.overlayAlpha; panel.alpha = maxOf(settings.overlayAlpha, 0.6f) }

    private fun setExpanded(on: Boolean) { expanded = on; panel.visibility = if (on) VISIBLE else GONE; place() }

    /** Bubble at its saved side and height; the panel opens toward the middle of the screen. */
    private fun place() {
        if (width == 0) return
        val right = settings.bubbleRight
        val bx = if (right) width - bubbleSize - margin else margin
        val by = ((height - bubbleSize) * settings.bubbleY).roundToInt().coerceIn(margin, maxOf(margin, height - bubbleSize - margin))
        bubble.x = bx.toFloat(); bubble.y = by.toFloat()
        if (expanded) {
            panel.measure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.AT_MOST), MeasureSpec.makeMeasureSpec(height, MeasureSpec.AT_MOST))
            val pw = panel.measuredWidth; val ph = panel.measuredHeight
            panel.x = (if (right) bx - pw - margin else bx + bubbleSize + margin).toFloat().coerceIn(0f, (width - pw).toFloat().coerceAtLeast(0f))
            panel.y = by.toFloat().coerceIn(0f, (height - ph).toFloat().coerceAtLeast(0f))
        }
    }

    private inner class Bubble : View(context) {
        var label = "…"
        var ring = Color.GRAY
        private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.argb(220, 22, 26, 34) }
        private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply { style = Paint.Style.STROKE; strokeWidth = 3 * dp }
        private val text = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = Color.WHITE; textAlign = Paint.Align.CENTER; textSize = 17 * dp; typeface = Typeface.DEFAULT_BOLD
        }
        private val slop = ViewConfiguration.get(context).scaledTouchSlop
        private var downX = 0f; private var downY = 0f; private var startX = 0f; private var startY = 0f
        private var dragging = false

        override fun onDraw(c: Canvas) {
            val r = width / 2f
            c.drawCircle(r, r, r - stroke.strokeWidth, fill)
            stroke.color = ring; c.drawCircle(r, r, r - stroke.strokeWidth, stroke)
            c.drawText(label, r, r - (text.ascent() + text.descent()) / 2, text)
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
