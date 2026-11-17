package com.androidmac.client

import android.content.Intent
import android.content.res.ColorStateList
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.inputmethod.EditorInfo
import android.widget.*
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.androidmac.client.discovery.DiscoveredServer
import com.androidmac.client.discovery.NsdDiscovery
import com.androidmac.client.security.TrustedMacs
import com.androidmac.client.ui.*
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** Start screen: Macs found on the network as cards, a folded manual address entry, and settings. */
class MainActivity : AppCompatActivity() {
    private lateinit var host: EditText
    private lateinit var port: EditText
    private lateinit var status: TextView
    private lateinit var list: LinearLayout
    private lateinit var manual: LinearLayout
    private lateinit var chevron: ImageView
    private lateinit var modeBar: LinearLayout
    private lateinit var headline: TextView
    private lateinit var modeHint: TextView
    private lateinit var stage: LinkStage
    private var renderedMode = "display"
    private var discoveryJob: Job? = null
    private lateinit var settings: ClientSettings
    /**
     * Mac name → its current address, in the order found. Keyed by name so a Mac that moved networks
     * (home Wi‑Fi ↔ hotspot) shows once, at its new address, not again beside a stale one.
     */
    private val found = LinkedHashMap<String, DiscoveredServer>()
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private var currentNetwork: Network? = null
    private var autoTried = false

    private fun modeHintText(mode: String) = if (mode == "inputshare") {
        "갤탭 화면은 그대로 두고 맥 키보드·마우스·트랙패드를 공유합니다."
    } else {
        "맥 화면을 확장하거나 펜 타블렛으로 사용합니다."
    }

    private fun headlineText(mode: String) = if (mode == "inputshare") "맥의 키보드와 마우스를\n탭에서도" else "탭을 맥의\n두 번째 화면으로"

    private fun applyModeSelection(mode: String) {
        renderedMode = mode
        settings.connectionMode = mode
        headline.text = headlineText(mode)
        modeHint.text = modeHintText(mode)
        stage.mode = mode
    }

    private fun connect(hostname: String, p: Int) {
        val mac = found.values.firstOrNull { it.host == hostname }
        val name = mac?.name ?: hostname
        settings.lastMac = mac?.name ?: settings.lastMac
        val target = if (settings.connectionMode == "inputshare") InputShareActivity::class.java else DisplayActivity::class.java
        startActivity(Intent(this, target).putExtra("host", hostname).putExtra("port", p).putExtra("name", name))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        DebugAlign.register(this) // debug builds: alignment A/B switch over adb (see DebugAlign)
        val prefs = getSharedPreferences("connection", MODE_PRIVATE)
        settings = ClientSettings(this)
        window.statusBarColor = Palette.BG; window.navigationBarColor = Palette.BG

        // Left: what connecting will do, as a picture and a line. Right: how, and to which Mac.
        renderedMode = settings.connectionMode
        stage = LinkStage(this).apply { mode = renderedMode }
        headline = label(headlineText(renderedMode), 32f, bold = true).apply { setLineSpacing(dp(4f).toFloat(), 1f); letterSpacing = -0.01f }
        modeHint = label(modeHintText(renderedMode), 16f, Palette.MUTED).apply { setLineSpacing(dp(3f).toFloat(), 1f) }
        val intro = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            addView(LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
                addView(ImageView(context).apply {
                    setImageResource(R.mipmap.ic_launcher); background = rounded(Palette.SURFACE, dp(11f).toFloat()); clipToOutline = true
                }, LinearLayout.LayoutParams(dp(40f), dp(40f)))
                addView(label("MacTab", 20f, bold = true), LinearLayout.LayoutParams(-2, -2).apply { marginStart = dp(12f) })
            })
            addView(stage, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(52f) })
            addView(headline, LinearLayout.LayoutParams(-2, -2).apply { topMargin = dp(40f) })
            addView(modeHint, LinearLayout.LayoutParams(-2, -2).apply { topMargin = dp(12f) })
            addView(label("화질·해상도와 확장 모니터·펜 타블렛 전환은 맥의 메뉴 막대에서 정합니다.", 13f, Palette.FAINT)
                .apply { setLineSpacing(dp(3f).toFloat(), 1f) }, LinearLayout.LayoutParams(-2, -2).apply { topMargin = dp(28f) })
        }

        list = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        status = label("같은 Wi‑Fi의 맥을 찾는 중…", 13f, Palette.MUTED)
        host = field("맥의 IP 주소", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS).apply {
            setText(prefs.getString("host", ""))
        }
        port = field("포트", InputType.TYPE_CLASS_NUMBER).apply { setText(prefs.getInt("port", 9000).toString()) }
        val submit = {
            val hostname = host.text.toString().trim(); val p = port.text.toString().toIntOrNull()
            if (hostname.isEmpty() || p == null || p !in 1..65535) status.text = "맥 주소와 올바른 포트를 입력해 주세요"
            else { prefs.edit().putString("host", hostname).putInt("port", p).apply(); connect(hostname, p) }
        }
        port.setOnEditorActionListener { _, id, _ -> if (id == EditorInfo.IME_ACTION_DONE || id == EditorInfo.IME_ACTION_GO) { submit(); true } else false }
        port.imeOptions = EditorInfo.IME_ACTION_GO

        chevron = icon(R.drawable.ic_expand, Palette.MUTED)
        manual = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL; visibility = View.GONE
            setPadding(dp(18f), 0, dp(18f), dp(18f))
            addView(host, LinearLayout.LayoutParams(0, dp(48f), 1f))
            addView(port, LinearLayout.LayoutParams(dp(96f), dp(48f)).apply { marginStart = dp(10f) })
            addView(pillButton("연결") { submit() }, LinearLayout.LayoutParams(-2, dp(44f)).apply { marginStart = dp(10f) })
        }
        val manualCard = Card(this).apply {
            addView(LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
                setPadding(dp(18f), 0, dp(14f), 0); minimumHeight = dp(56f)
                background = pressable(rounded(Palette.SURFACE, 0f)); isClickable = true
                addView(label("주소 직접 입력", 16f, Palette.MUTED), LinearLayout.LayoutParams(0, -2, 1f))
                addView(chevron)
                setOnClickListener { setManual(manual.visibility != View.VISIBLE) }
            })
            addView(manual)
        }

        modeBar = segmented(listOf("display" to "모니터 연결", "inputshare" to "인풋 쉐어"), renderedMode) { picked ->
            applyModeSelection(picked)
        }
        fun heading(text: String) = label(text, 13f, Palette.MUTED, bold = true).apply { letterSpacing = 0.02f }
        val connectColumn = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            addView(heading("연결 방식").apply { setPadding(dp(4f), 0, 0, dp(10f)) })
            addView(modeBar)
            addView(heading("근처의 맥").apply { setPadding(dp(4f), dp(28f), 0, dp(10f)) })
            addView(list)
            addView(manualCard, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(10f) })
            addView(status.apply { setPadding(dp(4f), dp(14f), 0, 0) })
        }

        val row = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            setPadding(dp(72f), dp(48f), dp(72f), dp(48f))
            addView(intro, LinearLayout.LayoutParams(0, -2, 1f))
            // Down by the brand row (40) and its gap (52), less the heading above the mode bar (measured 28 dp on the
            // tablet), so the mode bar's top edge meets the picture's.
            addView(connectColumn, LinearLayout.LayoutParams(dp(460f), -2).apply { marginStart = dp(48f); topMargin = dp(64f) })
        }
        val root = FrameLayout(this).apply {
            setBackgroundColor(Palette.BG)
            addView(ScrollView(context).apply { isFillViewport = true; addView(FrameLayout(context).apply {
                addView(row, FrameLayout.LayoutParams(-1, -2, Gravity.CENTER).apply { width = minOf(dp(1100f), resources.displayMetrics.widthPixels) })
            }) }, FrameLayout.LayoutParams(-1, -1))
            addView(iconButton(R.drawable.ic_settings, Palette.MUTED, 48f) {
                startActivity(Intent(this@MainActivity, SettingsActivity::class.java))
            }, FrameLayout.LayoutParams(dp(48f), dp(48f), Gravity.TOP or Gravity.END).apply { setMargins(0, dp(20f), dp(24f), 0) })
        }
        setContentView(root)
        showMacs()
    }

    private fun field(hintText: String, type: Int) = EditText(this).apply {
        hint = hintText; setSingleLine(); inputType = type; textSize = 16f
        setTextColor(Palette.TEXT); setHintTextColor(Palette.MUTED)
        setPadding(dp(14f), 0, dp(14f), 0)
        background = rounded(Palette.BG, dp(12f).toFloat(), Palette.LINE, maxOf(1, dp(1f)))
        backgroundTintList = null
        highlightColor = withAlpha(Palette.ACCENT, 90)
    }

    private fun setManual(open: Boolean) {
        manual.visibility = if (open) View.VISIBLE else View.GONE
        chevron.animate().rotation(if (open) 180f else 0f).setDuration(160).start()
        if (open) host.requestFocus()
    }

    /** One card per Mac found; a placeholder while none is. */
    private fun showMacs() {
        list.removeAllViews()
        stage.found = found.isNotEmpty()
        if (found.isEmpty()) {
            list.addView(Card(this).apply {
                addView(LinearLayout(context).apply {
                    orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
                    setPadding(dp(18f), dp(18f), dp(18f), dp(18f))
                    addView(ProgressBar(context).apply { indeterminateTintList = ColorStateList.valueOf(Palette.MUTED) },
                        LinearLayout.LayoutParams(dp(22f), dp(22f)))
                    addView(LinearLayout(context).apply {
                        orientation = LinearLayout.VERTICAL
                        addView(label("맥을 찾는 중", 16f))
                        addView(label("맥에서 MacTab을 켜 두세요. 같은 Wi‑Fi에 있으면 여기에 나타납니다.", 13f, Palette.MUTED)
                            .apply { setPadding(0, dp(2f), 0, 0) })
                    }, LinearLayout.LayoutParams(0, -2, 1f).apply { marginStart = dp(16f) })
                })
            })
            return
        }
        val paired = TrustedMacs(this).all().values.toSet()
        found.values.forEachIndexed { i, mac ->
            list.addView(Card(this).apply {
                addView(LinearLayout(context).apply {
                    orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
                    setPadding(dp(16f), dp(16f), dp(16f), dp(16f))
                    background = pressable(rounded(Palette.SURFACE, 0f)); isClickable = true
                    setOnClickListener { connect(mac.host, mac.port) }
                    addView(icon(R.drawable.ic_laptop, Palette.TEXT).apply {
                        val pad = dp(11f); setPadding(pad, pad, pad, pad)
                        background = rounded(Palette.RAISED, dp(13f).toFloat())
                        layoutParams = LinearLayout.LayoutParams(dp(46f), dp(46f))
                    })
                    addView(LinearLayout(context).apply {
                        orientation = LinearLayout.VERTICAL
                        addView(LinearLayout(context).apply {
                            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
                            addView(label(mac.name, 17f, bold = true).apply {
                                maxLines = 1; maxWidth = dp(200f); ellipsize = android.text.TextUtils.TruncateAt.END
                            })
                            // Green only says "this one is already trusted"; the word stays quiet.
                            if (mac.name in paired) {
                                addView(View(context).apply { background = rounded(Palette.GREEN, dp(3f).toFloat()) },
                                    LinearLayout.LayoutParams(dp(6f), dp(6f)).apply { marginStart = dp(10f) })
                                addView(label("페어링됨", 12f, Palette.MUTED), LinearLayout.LayoutParams(-2, -2).apply { marginStart = dp(5f) })
                            }
                        })
                        val here = onThisNetwork(mac.host)
                        val where = when (here) { true -> "이 탭과 같은 네트워크"; false -> "다른 네트워크 · 연결 안 될 수 있음"; null -> null }
                        addView(label(listOfNotNull(where, "${mac.host}").joinToString(" · "), 13f, Palette.MUTED).tabular().apply { setPadding(0, dp(3f), 0, 0) })
                    }, LinearLayout.LayoutParams(0, -2, 1f).apply { marginStart = dp(14f) })
                    addView(pillButton("연결") { connect(mac.host, mac.port) }, LinearLayout.LayoutParams(-2, -2).apply { marginStart = dp(12f) })
                })
            }, LinearLayout.LayoutParams(-1, -2).apply { if (i > 0) topMargin = dp(10f) })
        }
    }

    override fun onStart() {
        super.onStart()
        val savedMode = settings.connectionMode
        if (savedMode != renderedMode) modeBar.findViewWithTag<View>(savedMode)?.performClick()
        // A network change drops every Mac found on the old one; the default network callback reports the
        // current network at once, so the first callback only records it.
        val cm = getSystemService(ConnectivityManager::class.java)
        networkCallback = object : ConnectivityManager.NetworkCallback() {
            override fun onLinkPropertiesChanged(network: Network, lp: LinkProperties) {
                runOnUiThread {
                    if (networkCallback !== this) return@runOnUiThread
                    if (currentNetwork != null && currentNetwork != network) { found.clear(); startDiscovery() }
                    currentNetwork = network; showMacs()
                }
            }
        }.also { runCatching { cm.registerDefaultNetworkCallback(it) } }
        found.clear()
        startDiscovery()
    }

    /** Whether [host] is in a subnet of the tablet's current network; null when that is unknown. */
    private fun onThisNetwork(host: String): Boolean? {
        val cm = getSystemService(ConnectivityManager::class.java)
        val lp = cm.getLinkProperties(cm.activeNetwork) ?: return null
        val target = runCatching { java.net.InetAddress.getByName(host) }.getOrNull() as? java.net.Inet4Address ?: return null
        val nets = lp.linkAddresses.filter { it.address is java.net.Inet4Address }
        if (nets.isEmpty()) return null
        return nets.any { la ->
            val bits = la.prefixLength
            val mask = if (bits == 0) 0 else -1 shl (32 - bits)
            fun v(a: java.net.InetAddress) = java.nio.ByteBuffer.wrap(a.address).int
            (v(la.address) and mask) == (v(target) and mask)
        }
    }

    private fun startDiscovery() {
        discoveryJob?.cancel()
        showMacs()
        discoveryJob = lifecycleScope.launch {
            try {
                NsdDiscovery(this@MainActivity).discover().collect { mac ->
                    if (mac.lost) { found.remove(mac.name); showMacs(); return@collect }
                    // A Mac on two networks at once: keep the address on the tablet's network.
                    val old = found[mac.name]
                    if (old == null || old.host == mac.host || onThisNetwork(mac.host) != false || onThisNetwork(old.host) == false) found[mac.name] = mac
                    showMacs()
                    if (found[mac.name] != mac) return@collect // an address on another network; the kept one stays
                    status.text = ""
                    if (!host.hasFocus() && !port.hasFocus()) { host.setText(mac.host); port.setText(mac.port.toString()) }
                    if (settings.autoConnect && !autoTried && mac.name == settings.lastMac) {
                        autoTried = true // once per launch: leaving the display does not reconnect
                        status.text = "${mac.name}에 자동 연결"
                        connect(mac.host, mac.port)
                    }
                }
            } catch (e: Exception) {
                if (e !is kotlinx.coroutines.CancellationException) { status.text = "자동 검색을 사용할 수 없습니다. 맥 주소를 직접 입력해 주세요"; setManual(true) }
            }
        }
    }

    override fun onStop() {
        discoveryJob?.cancel(); discoveryJob = null
        networkCallback?.let { cb -> runCatching { getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(cb) } }
        networkCallback = null; currentNetwork = null
        super.onStop()
    }
}
