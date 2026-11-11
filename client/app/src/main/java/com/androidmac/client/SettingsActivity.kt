package com.androidmac.client

import android.graphics.Color
import android.os.Bundle
import android.view.Gravity
import android.widget.*
import androidx.appcompat.app.AlertDialog
import androidx.appcompat.app.AppCompatActivity
import com.androidmac.client.security.Identity
import com.androidmac.client.security.TrustedMacs

/** Tablet settings: input, orientation, status overlay, auto connect and paired Macs. */
class SettingsActivity : AppCompatActivity() {
    private lateinit var settings: ClientSettings
    private lateinit var trusted: TrustedMacs
    private lateinit var macs: LinearLayout

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        settings = ClientSettings(this); trusted = TrustedMacs(this)
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL; setPadding(64, 48, 64, 48); setBackgroundColor(Color.rgb(14, 18, 26))
        }
        fun text(value: String, size: Float, color: Int = Color.WHITE) = TextView(this).apply {
            text = value; textSize = size; setTextColor(color); setPadding(0, 14, 0, 6)
        }
        fun section(title: String) = root.addView(text(title, 15f, Color.rgb(120, 170, 255)).apply { setPadding(0, 36, 0, 6) })
        fun toggle(title: String, hint: String, value: Boolean, set: (Boolean) -> Unit) {
            root.addView(Switch(this).apply {
                text = title; textSize = 18f; setTextColor(Color.WHITE); isChecked = value; setPadding(0, 12, 0, 0)
                setOnCheckedChangeListener { _, on -> set(on) }
            })
            root.addView(text(hint, 13f, Color.GRAY).apply { setPadding(0, 0, 0, 8) })
        }

        root.addView(text("설정", 30f))
        root.addView(text("해상도·프레임률·모드는 맥의 메뉴 막대에서 정합니다. 여기 설정은 다음 연결부터 적용됩니다.", 14f, Color.GRAY))

        section("입력")
        toggle("손가락 제스처", "한 손가락 탭·끌기는 클릭·드래그, 길게 누르기와 두 손가락 탭은 오른쪽 클릭, 두 손가락 끌기는 스크롤. 펜을 쓰는 동안에는 무시합니다.",
            settings.fingerGestures) { settings.fingerGestures = it }

        section("화면")
        root.addView(RadioGroup(this).apply {
            orientation = RadioGroup.HORIZONTAL
            listOf("auto" to "자동 회전", "landscape" to "가로 고정", "portrait" to "세로 고정").forEachIndexed { i, (key, label) ->
                addView(RadioButton(this@SettingsActivity).apply {
                    id = 100 + i; text = label; textSize = 17f; setTextColor(Color.WHITE); setPadding(8, 0, 40, 0)
                    isChecked = settings.orientation == key
                    setOnCheckedChangeListener { _, on -> if (on) settings.orientation = key }
                })
            }
        })
        root.addView(text("세로로 돌리면 맥의 확장 모니터도 세로가 됩니다.", 13f, Color.GRAY))
        root.addView(text("연결 정보·투명도·연결 종료는 화면 가장자리의 둥근 버튼을 눌러 엽니다. 끌어서 옮길 수 있습니다.", 13f, Color.GRAY))

        section("연결")
        toggle("자동 연결", "앱을 열면 마지막으로 연결한 맥을 찾는 즉시 연결합니다.", settings.autoConnect) { settings.autoConnect = it }

        section("페어링된 맥")
        macs = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        root.addView(macs)
        root.addView(text("이 태블릿의 인증서 지문: ${Identity.fingerprint.take(12)}…", 12f, Color.GRAY).apply { setPadding(0, 24, 0, 0) })
        listMacs()

        setContentView(ScrollView(this).apply { setBackgroundColor(Color.rgb(14, 18, 26)); addView(root) })
    }

    private fun listMacs() {
        macs.removeAllViews()
        val all = trusted.all()
        if (all.isEmpty()) {
            macs.addView(TextView(this).apply { text = "없음. 처음 연결할 때 양쪽에 같은 코드가 보이면 승인해 페어링합니다."; setTextColor(Color.GRAY); textSize = 14f })
            return
        }
        for ((fp, name) in all) {
            macs.addView(LinearLayout(this).apply {
                orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
                addView(TextView(this@SettingsActivity).apply {
                    text = "$name  ·  ${fp.take(12)}…"; textSize = 16f; setTextColor(Color.WHITE)
                }, LinearLayout.LayoutParams(0, -2, 1f))
                addView(Button(this@SettingsActivity).apply {
                    text = "페어링 해제"
                    setOnClickListener {
                        AlertDialog.Builder(this@SettingsActivity).setTitle("$name 페어링 해제")
                            .setMessage("다음 연결 때 양쪽에서 코드를 다시 확인해야 합니다.")
                            .setPositiveButton("해제") { _, _ -> trusted.remove(fp); listMacs() }
                            .setNegativeButton("취소", null).show()
                    }
                })
            })
        }
    }
}
