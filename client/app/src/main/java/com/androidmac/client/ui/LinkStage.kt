package com.androidmac.client.ui

import android.animation.ValueAnimator
import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.DashPathEffect
import android.graphics.Paint
import android.graphics.Path
import android.graphics.RectF
import android.view.View
import android.view.animation.LinearInterpolator
import android.view.animation.PathInterpolator
import kotlin.math.PI
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.math.sin

/**
 * The start screen's picture of what connecting will do, drawn as line art: a Mac and this tablet side by side.
 * In "display" mode a window slides from the Mac's screen onto the tablet's, cut at each screen's edge the way
 * an extended desktop cuts it; in "inputshare" mode the tablet keeps its own home screen and only the Mac's
 * pointer crosses over. Until a Mac is [found] its outline is dashed and breathing, and nothing crosses.
 *
 * All sizes below are in dp on a 438 × 136 canvas (guesses tuned by eye, not measured from anything); the canvas
 * shrinks to fit a narrower view. One slow loop, stopped while the view is not shown.
 */
@SuppressLint("ViewConstructor")
class LinkStage(context: Context) : View(context) {
    var mode = "display"
        set(v) { field = v; invalidate() }
    var found = false
        set(v) { field = v; invalidate() }

    private companion object {
        const val W = 438f
        const val H = 136f
        const val LOOP_MS = 7000L
        val BRIGHT = Color.rgb(205, 205, 210)
        val DESK = Color.rgb(20, 20, 22)
    }

    private val density = resources.displayMetrics.density
    private val line = Paint(Paint.ANTI_ALIAS_FLAG).apply { style = Paint.Style.STROKE; strokeWidth = 1.5f; strokeJoin = Paint.Join.ROUND }
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG)
    private val dash = DashPathEffect(floatArrayOf(5f, 5f), 0f)
    private val ease = PathInterpolator(0.45f, 0f, 0.2f, 1f)

    // Outlines, and the glass inside each bezel: what the travelling window or pointer is clipped to.
    private val macScreen = RectF(21f, 1f, 217f, 125f)
    private val macBase = RectF(1f, 125f, 237f, 133f)
    private val macGlass = RectF(27f, 7f, 211f, 119f)
    private val tab = RectF(281f, 29f, 437f, 133f)
    private val tabGlass = RectF(287f, 35f, 431f, 127f)
    private val glass = Path().apply {
        addRoundRect(macGlass, 4f, 4f, Path.Direction.CW); addRoundRect(tabGlass, 6f, 6f, Path.Direction.CW)
    }
    private val pointer = Path().apply { // the Mac arrow, tip at the origin
        moveTo(0f, 0f); lineTo(0f, 19f); lineTo(5f, 14.6f); lineTo(8.6f, 22.3f); lineTo(11.5f, 21f)
        lineTo(8f, 13.5f); lineTo(14.4f, 13.5f); close()
    }

    private var t = 0f
    private val loop = ValueAnimator.ofFloat(0f, 1f).apply {
        duration = LOOP_MS; repeatCount = ValueAnimator.INFINITE; interpolator = LinearInterpolator()
        addUpdateListener { t = it.animatedValue as Float; invalidate() }
    }

    override fun onMeasure(widthSpec: Int, heightSpec: Int) {
        val w = MeasureSpec.getSize(widthSpec)
        setMeasuredDimension(w, (H * scaleFor(w)).roundToInt())
    }
    private fun scaleFor(w: Int) = min(density, w / W)

    override fun onVisibilityAggregated(isVisible: Boolean) {
        super.onVisibilityAggregated(isVisible)
        if (isVisible && ValueAnimator.areAnimatorsEnabled()) { if (!loop.isStarted) loop.start() } else loop.cancel()
    }

    /** Where the traveller is between the Mac (0) and the tablet (1): over, rest, back, rest. */
    private fun travel(): Float = when {
        !ValueAnimator.areAnimatorsEnabled() -> 0.5f // animations off: shown straddling both screens
        t < 0.34f -> ease.getInterpolation(t / 0.34f)
        t < 0.5f -> 1f
        t < 0.84f -> 1f - ease.getInterpolation((t - 0.5f) / 0.34f)
        else -> 0f
    }

    override fun onDraw(c: Canvas) {
        val s = scaleFor(width)
        c.scale(s, s)

        fill.color = DESK
        c.drawRoundRect(macGlass, 4f, 4f, fill); c.drawRoundRect(tabGlass, 6f, 6f, fill)

        // The Mac: solid once found; dashed and breathing while it is being looked for.
        line.color = if (found) BRIGHT else Palette.FAINT
        line.pathEffect = if (found) null else dash
        line.alpha = if (found) 255 else (255 * (0.6f + 0.3f * sin(2 * PI * t * 3).toFloat())).roundToInt()
        c.drawRoundRect(macScreen, 9f, 9f, line); c.drawRoundRect(macBase, 4f, 4f, line)
        line.pathEffect = null; line.alpha = 255; line.color = BRIGHT
        c.drawRoundRect(tab, 11f, 11f, line)

        if (mode == "inputshare") {
            // The tablet keeps its own home screen: two rows of app icons.
            fill.color = Color.rgb(48, 48, 52)
            for (row in 0..1) for (col in 0..3) {
                val x = tabGlass.left + 18f + col * 30f; val y = tabGlass.top + 16f + row * 32f
                c.drawRoundRect(x, y, x + 18f, y + 18f, 5f, 5f, fill)
            }
        }
        if (!found) return

        val p = travel()
        val x = macGlass.centerX() + (tabGlass.centerX() - macGlass.centerX()) * p
        val y = macGlass.centerY() + (tabGlass.centerY() - macGlass.centerY()) * p
        c.save(); c.clipPath(glass)
        if (mode == "inputshare") {
            c.translate(x - 5f, y - 9f)
            fill.color = Palette.TEXT; c.drawPath(pointer, fill)
            line.color = Color.BLACK; line.strokeWidth = 1f; c.drawPath(pointer, line); line.strokeWidth = 1.5f
        } else {
            // A window: title bar dots and two lines of content.
            fill.color = Color.rgb(236, 236, 240); c.drawRoundRect(x - 46f, y - 31f, x + 46f, y + 31f, 6f, 6f, fill)
            fill.color = Color.rgb(150, 150, 156)
            for (k in 0..2) c.drawCircle(x - 38f + k * 7f, y - 23f, 2f, fill)
            fill.color = Color.rgb(196, 196, 202)
            c.drawRoundRect(x - 38f, y - 10f, x + 30f, y - 5f, 2.5f, 2.5f, fill)
            c.drawRoundRect(x - 38f, y + 2f, x + 10f, y + 7f, 2.5f, 2.5f, fill)
        }
        c.restore()
    }
}
