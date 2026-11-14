package com.androidmac.client.ui

import android.animation.ValueAnimator
import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Canvas
import android.graphics.Paint
import android.view.Gravity
import android.view.View
import android.view.animation.PathInterpolator
import android.widget.LinearLayout

/**
 * What the display screen shows in its centre while there is no picture to look at: the Mac's name, the current
 * step with a moving line, and a way out. Three looks: [Mode.PROGRESS] while connecting or reconnecting (취소),
 * [Mode.FAILED] when the session ended (돌아가기), and [Mode.HINT], a small quiet pill for a note over a running
 * session (pen tablet mode), which takes no touches so the pen draws straight through it.
 */
@SuppressLint("ViewConstructor")
class StatusCard(context: Context, onLeave: () -> Unit) : LinearLayout(context) {
    enum class Mode { PROGRESS, FAILED, HINT }

    private val title = context.label("", 24f, bold = true)
    private val message = context.label("", 15f, Palette.MUTED)
    private val line = ProgressLine(context)
    private val cancel = context.pillButton("취소", filled = false) { onLeave() }
    private val back = context.pillButton("돌아가기") { onLeave() }

    /** True while a button is shown: only then may a pen press land on the card instead of the Mac. */
    var interactive = false
        private set

    init {
        orientation = VERTICAL; gravity = Gravity.CENTER_HORIZONTAL
        title.apply { maxLines = 1; ellipsize = android.text.TextUtils.TruncateAt.END; gravity = Gravity.CENTER; maxWidth = dp(360f) }
        message.apply { gravity = Gravity.CENTER; maxWidth = dp(360f); setLineSpacing(dp(3f).toFloat(), 1f) }
        // Wrap-content widths: a vertical LinearLayout's default is match-parent, which leaves a child out of the
        // card's own width, and the card then shrank to the progress line.
        addView(title, LayoutParams(-2, -2))
        addView(message, LayoutParams(-2, -2))
        addView(line, LayoutParams(dp(128f), dp(3f)).apply { topMargin = dp(22f) })
        addView(cancel, LayoutParams(-2, -2).apply { topMargin = dp(24f) })
        addView(back, LayoutParams(-2, -2).apply { topMargin = dp(24f) })
    }

    fun setTitle(text: String) { title.text = text }

    fun show(text: String, mode: Mode) {
        val hint = mode == Mode.HINT
        message.text = text
        message.setTextColor(if (mode == Mode.PROGRESS) Palette.MUTED else Palette.TEXT)
        (message.layoutParams as LayoutParams).topMargin = if (hint) 0 else dp(8f)
        title.visibility = if (hint) GONE else VISIBLE
        line.visibility = if (mode == Mode.PROGRESS) VISIBLE else GONE
        cancel.visibility = if (mode == Mode.PROGRESS) VISIBLE else GONE
        back.visibility = if (mode == Mode.FAILED) VISIBLE else GONE
        if (hint) setPadding(dp(22f), dp(12f), dp(22f), dp(12f)) else setPadding(dp(40f), dp(32f), dp(40f), dp(28f))
        background = rounded(Palette.SURFACE, dp(if (hint) 22f else 28f).toFloat(), Palette.LINE, hairline())
        interactive = !hint
        visibility = VISIBLE
        requestLayout()
    }

    /** Whether the window point ([wx], [wy]) is on the card while it has a button. */
    fun hits(wx: Float, wy: Float): Boolean {
        if (visibility != VISIBLE || !interactive) return false
        val at = IntArray(2).also { getLocationInWindow(it) }
        return wx >= at[0] && wx < at[0] + width && wy >= at[1] && wy < at[1] + height
    }
}

/** A thin track with a short bright run sweeping across it: work in progress of unknown length. */
private class ProgressLine(context: Context) : View(context) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)
    private var t = 0.5f
    private val sweep = ValueAnimator.ofFloat(0f, 1f).apply {
        duration = 1300; repeatCount = ValueAnimator.INFINITE; interpolator = PathInterpolator(0.45f, 0f, 0.55f, 1f)
        addUpdateListener { t = it.animatedValue as Float; invalidate() }
    }

    override fun onVisibilityAggregated(isVisible: Boolean) {
        super.onVisibilityAggregated(isVisible)
        if (isVisible && ValueAnimator.areAnimatorsEnabled()) { if (!sweep.isStarted) sweep.start() } else sweep.cancel()
    }

    override fun onDraw(c: Canvas) {
        val h = height.toFloat(); val r = h / 2; val run = width * 0.36f
        paint.color = Palette.LINE
        c.drawRoundRect(0f, 0f, width.toFloat(), h, r, r, paint)
        // The run enters from the left edge and leaves through the right, clipped by the view's bounds.
        val x = -run + (width + run) * t
        paint.color = Palette.TEXT
        c.drawRoundRect(maxOf(x, 0f), 0f, minOf(x + run, width.toFloat()), h, r, r, paint)
    }
}
