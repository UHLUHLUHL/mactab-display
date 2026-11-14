package com.androidmac.client.ui

import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.appcompat.app.AlertDialog
import androidx.appcompat.widget.SwitchCompat
import kotlin.math.roundToInt

/**
 * The app's palette, taken from its icon: black, white and the robot's green. Black is the page (the panel is
 * OLED), neutral greys are surfaces, white is the main action and green is used only to say "live" or "on".
 */
object Palette {
    val BG = Color.BLACK
    val SURFACE = Color.rgb(17, 17, 18)
    val RAISED = Color.rgb(30, 30, 32)
    val LINE = Color.rgb(44, 44, 47)
    val TEXT = Color.rgb(245, 245, 247)
    val MUTED = Color.rgb(142, 142, 147)
    val FAINT = Color.rgb(99, 99, 104)
    val ACCENT = TEXT
    val GREEN = Color.rgb(136, 212, 64) // measured from the icon artwork
    val AMBER = Color.rgb(255, 184, 0)
    val RED = Color.rgb(255, 95, 87)
}

/** Font weights by name; the system font (One UI Sans on the tablet) carries them all. */
object Weight { const val LIGHT = 300; const val REGULAR = 400; const val MEDIUM = 500; const val SEMIBOLD = 600 }

fun TextView.weight(w: Int) = apply { typeface = Typeface.create(Typeface.DEFAULT, w, false) }

/** Digits of equal width, so a changing number does not shift what follows it. */
fun TextView.tabular() = apply { fontFeatureSettings = "tnum" }

fun Context.dp(v: Float): Int = (v * resources.displayMetrics.density).roundToInt()
/** The thinnest visible outline: 1 px on this panel, where a hairline is all a surface needs on black. */
fun hairline() = 1
fun View.dp(v: Float): Int = context.dp(v)

fun withAlpha(color: Int, alpha: Int) = Color.argb(alpha, Color.red(color), Color.green(color), Color.blue(color))

/** A rounded rectangle, optionally outlined. [radius] in px. */
fun rounded(color: Int, radius: Float, stroke: Int = 0, strokeWidth: Int = 0) = GradientDrawable().apply {
    cornerRadius = radius; setColor(color); if (strokeWidth > 0) setStroke(strokeWidth, stroke)
}

/** [base] with a touch ripple clipped to its shape; [onLight] darkens it for a white surface. */
fun pressable(base: Drawable, mask: Drawable = base, onLight: Boolean = false) =
    RippleDrawable(ColorStateList.valueOf(if (onLight) Color.argb(56, 0, 0, 0) else Color.argb(40, 255, 255, 255)), base, mask)

fun Context.label(value: String, sp: Float, color: Int = Palette.TEXT, bold: Boolean = false) = TextView(this).apply {
    text = value; textSize = sp; setTextColor(color)
    if (bold) weight(Weight.SEMIBOLD)
}

/** A pill button: filled (white unless [color] says otherwise) for the main action, or a quiet tint of [color]. */
fun Context.pillButton(value: String, filled: Boolean = true, color: Int = Palette.ACCENT, onClick: () -> Unit) =
    label(value, 15f, bold = true).apply {
        val light = filled && Color.luminance(color) > 0.5f
        setTextColor(if (!filled) color else if (light) Color.BLACK else Color.WHITE)
        gravity = Gravity.CENTER; minHeight = dp(40f); setPadding(dp(20f), 0, dp(20f), 0)
        val r = dp(20f).toFloat()
        background = pressable(rounded(if (filled) color else withAlpha(color, 30), r), onLight = light)
        isClickable = true; isFocusable = true; setOnClickListener { onClick() }
    }

/** A tinted 24 dp vector icon, [size] dp square. */
fun Context.icon(res: Int, color: Int, size: Float = 24f) = ImageView(this).apply {
    setImageResource(res); imageTintList = ColorStateList.valueOf(color)
    layoutParams = LinearLayout.LayoutParams(dp(size), dp(size))
}

/** A round icon button with a ripple, [size] dp across. */
fun Context.iconButton(res: Int, color: Int, size: Float = 44f, onClick: () -> Unit) = ImageView(this).apply {
    setImageResource(res); imageTintList = ColorStateList.valueOf(color)
    val pad = dp((size - 24f) / 2f); setPadding(pad, pad, pad, pad)
    background = pressable(ColorDrawable(Color.TRANSPARENT), GradientDrawable().apply { shape = GradientDrawable.OVAL; setColor(Color.WHITE) })
    isClickable = true; isFocusable = true; setOnClickListener { onClick() }
    layoutParams = LinearLayout.LayoutParams(dp(size), dp(size))
}

/** A switch in the accent colour. */
fun Context.toggle(on: Boolean, changed: (Boolean) -> Unit) = SwitchCompat(this).apply {
    isChecked = on
    val states = arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf())
    thumbTintList = ColorStateList(states, intArrayOf(Color.WHITE, Color.rgb(190, 190, 195)))
    trackTintList = ColorStateList(states, intArrayOf(Palette.GREEN, Palette.LINE))
    setOnCheckedChangeListener { _, v -> changed(v) }
}

/** A grouped card: rows on one surface, separated by hairlines. */
class Card(context: Context) : LinearLayout(context) {
    init {
        orientation = VERTICAL
        background = rounded(Palette.SURFACE, dp(20f).toFloat(), Palette.LINE, hairline())
        clipToOutline = true
    }
    fun row(v: View) {
        if (childCount > 0) addView(View(context).apply { setBackgroundColor(Palette.LINE) },
            LayoutParams(-1, maxOf(1, dp(0.5f))).apply { marginStart = dp(18f) })
        addView(v, LayoutParams(-1, -2))
    }
}

/** A settings row: title and hint on the left, [end] on the right. */
fun Context.settingRow(title: String, hint: String?, end: View?) = LinearLayout(this).apply {
    orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
    setPadding(dp(18f), dp(14f), dp(14f), dp(14f)); minimumHeight = dp(56f)
    addView(LinearLayout(context).apply {
        orientation = LinearLayout.VERTICAL
        addView(label(title, 17f))
        if (hint != null) addView(label(hint, 13f, Palette.MUTED).apply { setPadding(0, dp(3f), 0, 0); setLineSpacing(dp(2f).toFloat(), 1f) })
    }, LinearLayout.LayoutParams(0, -2, 1f))
    if (end != null) addView(end, LinearLayout.LayoutParams(-2, -2).apply { marginStart = dp(16f) })
}

/** A segmented control; [onPick] gets the chosen key. */
fun Context.segmented(options: List<Pair<String, String>>, selected: String, onPick: (String) -> Unit): LinearLayout {
    val bar = LinearLayout(this).apply {
        orientation = LinearLayout.HORIZONTAL; setPadding(dp(3f), dp(3f), dp(3f), dp(3f))
        background = rounded(Palette.BG, dp(14f).toFloat(), Palette.LINE, hairline())
    }
    val items = options.map { (key, text) ->
        label(text, 15f, Palette.MUTED, bold = true).apply {
            gravity = Gravity.CENTER; minHeight = dp(40f); tag = key; isClickable = true
        }
    }
    fun paint(key: String) = items.forEach {
        val on = it.tag == key
        it.setTextColor(if (on) Palette.TEXT else Palette.MUTED)
        it.background = if (on) rounded(Palette.LINE, dp(11f).toFloat()) else null // 14 dp track − 3 dp inset: concentric
    }
    items.forEach { v ->
        v.setOnClickListener { paint(v.tag as String); onPick(v.tag as String) }
        bar.addView(v, LinearLayout.LayoutParams(0, -2, 1f))
    }
    paint(selected)
    return bar
}

/** One dialog button; [main] is filled, the rest are quiet. Every button closes the dialog after [run]. */
class DialogAction(val text: String, val main: Boolean = false, val color: Int = Palette.ACCENT, val run: () -> Unit = {})

/** A dark card dialog: [title], [body] and its [actions], the main one last. [onDismiss] runs however it closes. */
fun Context.cardDialog(
    title: String, body: List<View>, actions: List<DialogAction>, onDismiss: (() -> Unit)? = null, cancelable: Boolean = true,
): AlertDialog {
    lateinit var dialog: AlertDialog
    val content = LinearLayout(this).apply {
        orientation = LinearLayout.VERTICAL; setPadding(dp(28f), dp(26f), dp(28f), dp(22f))
        background = rounded(Palette.SURFACE, dp(28f).toFloat(), Palette.LINE, hairline())
        addView(label(title, 21f, bold = true))
        body.forEach { addView(it, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(12f) }) }
        addView(LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.END
            actions.forEachIndexed { i, a ->
                addView(pillButton(a.text, a.main, if (a.main) a.color else if (a.color == Palette.ACCENT) Palette.TEXT else a.color) {
                    a.run(); dialog.dismiss()
                }, LinearLayout.LayoutParams(-2, -2).apply { if (i > 0) marginStart = dp(10f) })
            }
        }, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(24f) })
    }
    dialog = AlertDialog.Builder(this).setView(content).setCancelable(cancelable).create()
    dialog.setOnShowListener {
        dialog.window?.apply {
            setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
            setLayout(dp(440f), ViewGroup.LayoutParams.WRAP_CONTENT)
        }
    }
    if (onDismiss != null) dialog.setOnDismissListener { onDismiss() }
    dialog.show()
    return dialog
}

/**
 * The six pairing digits, one per cell in two groups of three, so they are compared with the Mac's at a glance.
 * Sized to fit [cardDialog]'s 384 dp of content.
 */
fun Context.pairingCode(code: String) = LinearLayout(this).apply {
    orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER
    setPadding(0, dp(6f), 0, dp(6f))
    code.forEachIndexed { i, digit ->
        addView(label(digit.toString(), 30f).weight(Weight.MEDIUM).tabular().apply {
            gravity = Gravity.CENTER
            background = rounded(Palette.BG, dp(14f).toFloat(), Palette.LINE, hairline())
        }, LinearLayout.LayoutParams(dp(52f), dp(64f)).apply { if (i > 0) marginStart = dp(if (i == code.length / 2) 24f else 8f) })
    }
}
