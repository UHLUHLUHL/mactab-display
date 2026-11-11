package com.androidmac.client

import android.content.Intent
import android.graphics.Color
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.widget.*
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.androidmac.client.discovery.NsdDiscovery
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

class MainActivity : AppCompatActivity() {
    private lateinit var host: EditText
    private lateinit var port: EditText
    private lateinit var status: TextView
    private var discoveryJob: Job? = null
    private lateinit var settings: ClientSettings
    private val found = HashMap<String, String>() // host → mDNS name
    private var autoTried = false
    private fun connect(hostname: String, p: Int) {
        val name = found[hostname] ?: hostname
        settings.lastMac = found[hostname] ?: settings.lastMac
        startActivity(Intent(this, DisplayActivity::class.java).putExtra("host", hostname).putExtra("port", p).putExtra("name", name))
    }
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val prefs = getSharedPreferences("connection", MODE_PRIVATE)
        settings = ClientSettings(this)
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL; gravity = Gravity.CENTER
            setPadding(48, 24, 48, 24); setBackgroundColor(Color.rgb(14, 18, 26))
        }
        fun label(value: String, size: Float) = TextView(this).apply { text = value; textSize = size; setTextColor(Color.WHITE); gravity = Gravity.CENTER; setPadding(0, 10, 0, 10) }
        root.addView(label("MacTab", 32f))
        root.addView(label("갤럭시 탭을 맥의 화면과 펜 타블렛으로", 16f))
        val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER }
        host = EditText(this).apply {
            hint = "맥의 IP 주소"; setSingleLine(); setTextColor(Color.WHITE); setHintTextColor(Color.GRAY)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
            setText(prefs.getString("host", ""))
        }
        port = EditText(this).apply {
            hint = "포트"; setSingleLine(); inputType = InputType.TYPE_CLASS_NUMBER; setTextColor(Color.WHITE)
            setText(prefs.getInt("port", 9000).toString())
        }
        row.addView(host, LinearLayout.LayoutParams(440, LinearLayout.LayoutParams.WRAP_CONTENT))
        row.addView(port, LinearLayout.LayoutParams(130, LinearLayout.LayoutParams.WRAP_CONTENT)); root.addView(row)
        root.addView(Button(this).apply {
            text = "연결"
            setOnClickListener {
                val hostname = host.text.toString().trim(); val p = port.text.toString().toIntOrNull()
                if (hostname.isEmpty() || p == null || p !in 1..65535) {
                    status.text = "맥 주소와 올바른 포트를 입력해 주세요"; return@setOnClickListener
                }
                prefs.edit().putString("host", hostname).putInt("port", p).apply()
                connect(hostname, p)
            }
        }, LinearLayout.LayoutParams(300, LinearLayout.LayoutParams.WRAP_CONTENT))
        root.addView(Button(this).apply {
            text = "설정"; setOnClickListener { startActivity(Intent(this@MainActivity, SettingsActivity::class.java)) }
        }, LinearLayout.LayoutParams(300, LinearLayout.LayoutParams.WRAP_CONTENT))
        status = label("같은 네트워크의 맥을 찾는 중…", 14f); root.addView(status)
        root.addView(label("모드·해상도·프레임률은 맥의 메뉴 막대에서 설정합니다", 13f))
        setContentView(root)
    }
    override fun onStart() {
        super.onStart()
        discoveryJob = lifecycleScope.launch {
            try {
                NsdDiscovery(this@MainActivity).discover().collect { mac ->
                    found[mac.host] = mac.name
                    status.text = "${mac.name} · ${mac.host}:${mac.port}"
                    if (!host.hasFocus() && !port.hasFocus()) { host.setText(mac.host); port.setText(mac.port.toString()) }
                    if (settings.autoConnect && !autoTried && mac.name == settings.lastMac) {
                        autoTried = true // once per launch: leaving the display does not reconnect
                        status.text = "${mac.name}에 자동 연결"
                        connect(mac.host, mac.port)
                    }
                }
            } catch (e: Exception) { if (e !is kotlinx.coroutines.CancellationException) status.text = "자동 검색을 사용할 수 없습니다. 맥 주소를 직접 입력해 주세요" }
        }
    }
    override fun onStop() { discoveryJob?.cancel(); discoveryJob = null; super.onStop() }
}
