package com.androidmac.client

import android.os.Bundle
import android.view.Gravity
import android.widget.*
import androidx.appcompat.app.AppCompatActivity
import com.androidmac.client.security.Identity
import com.androidmac.client.security.TrustedMacs
import com.androidmac.client.ui.*

/** Tablet settings as grouped cards: input, orientation, connection and paired Macs. */
class SettingsActivity : AppCompatActivity() {
    private lateinit var settings: ClientSettings
    private lateinit var trusted: TrustedMacs
    private lateinit var macs: FrameLayout

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        settings = ClientSettings(this); trusted = TrustedMacs(this)
        window.statusBarColor = Palette.BG; window.navigationBarColor = Palette.BG
        val column = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; setPadding(0, dp(24f), 0, dp(48f)) }
        fun section(title: String, card: Card, note: String? = null) {
            column.addView(label(title, 14f, Palette.MUTED, bold = true).apply { setPadding(dp(18f), dp(28f), 0, dp(8f)) })
            column.addView(card)
            if (note != null) column.addView(label(note, 13f, Palette.MUTED).apply {
                setPadding(dp(18f), dp(8f), dp(18f), 0); setLineSpacing(dp(2f).toFloat(), 1f)
            })
        }

        column.addView(LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL
            addView(iconButton(R.drawable.ic_back, Palette.TEXT, 48f) { finish() })
            addView(label("설정", 30f, bold = true).apply { setPadding(dp(8f), 0, 0, 0) })
        })
        column.addView(label("여기 설정은 다음 연결부터 적용됩니다. 화질·해상도·모드는 맥의 메뉴 막대에서 정합니다.", 14f, Palette.MUTED)
            .apply { setPadding(dp(18f), dp(6f), dp(18f), 0) })

        section("입력", Card(this).apply {
            row(settingRow("손가락 제스처",
                "탭·끌기는 클릭·드래그, 길게 누르기와 두 손가락 탭은 오른쪽 클릭, 두 손가락은 스크롤·확대, 네 손가락은 스페이스 전환·Mission Control. 펜을 쓰는 동안에는 무시합니다.",
                toggle(settings.fingerGestures) { settings.fingerGestures = it }))
        })

        section("화면 표시", Card(this).apply {
            row(LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL; setPadding(dp(14f), dp(14f), dp(14f), dp(14f))
                addView(segmented(listOf("smooth" to "부드러움 우선", "latency" to "지연 우선"), settings.presentMode) {
                    settings.presentMode = it
                })
            })
        }, "부드러움 우선은 맥이 그린 간격 그대로 고르게 보여 줘서 끊김이 거의 없고, 화면이 약 6 ms 늦게 따라옵니다. 지연 우선은 받는 즉시 보여 줘서 더 빠르지만 프레임이 가끔 건너뜁니다.")

        section("화면 방향", Card(this).apply {
            row(LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL; setPadding(dp(14f), dp(14f), dp(14f), dp(14f))
                addView(segmented(listOf("auto" to "자동", "landscape" to "가로", "portrait" to "세로"), settings.orientation) {
                    settings.orientation = it
                })
            })
        }, "세로로 돌리면 맥의 확장 모니터도 세로가 됩니다. 연결 정보·투명도·연결 끊기는 화면 가장자리의 둥근 버튼으로 엽니다.")

        section("연결", Card(this).apply {
            row(settingRow("자동 연결", "앱을 열면 선택한 연결 방식으로 마지막 맥에 바로 연결합니다.",
                toggle(settings.autoConnect) { settings.autoConnect = it }))
        })

        macs = FrameLayout(this)
        section("페어링된 맥", Card(this).apply { row(macs) }, "이 태블릿의 인증서 지문 ${Identity.fingerprint.take(12)}…")
        listMacs()

        setContentView(ScrollView(this).apply {
            setBackgroundColor(Palette.BG)
            addView(FrameLayout(context).apply {
                addView(column, FrameLayout.LayoutParams(minOf(dp(720f), resources.displayMetrics.widthPixels - dp(32f)), -2,
                    Gravity.CENTER_HORIZONTAL))
            })
        })
    }

    private fun listMacs() {
        macs.removeAllViews()
        val list = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        macs.addView(list)
        val all = trusted.all()
        if (all.isEmpty()) {
            list.addView(settingRow("없음", "처음 연결할 때 양쪽에 같은 코드가 보이면 승인해 페어링합니다.", null))
            return
        }
        all.entries.forEachIndexed { i, (fp, name) ->
            if (i > 0) list.addView(android.view.View(this).apply { setBackgroundColor(Palette.LINE) },
                LinearLayout.LayoutParams(-1, maxOf(1, dp(0.5f))).apply { marginStart = dp(18f) })
            list.addView(settingRow(name.ifEmpty { "이름 없는 맥" }, "${fp.take(12)}…",
                pillButton("해제", filled = false, color = Palette.RED) {
                    cardDialog("$name 페어링 해제",
                        listOf(label("다음 연결 때 양쪽에서 코드를 다시 확인해야 합니다.", 15f, Palette.MUTED)),
                        listOf(DialogAction("취소"), DialogAction("해제", main = true, color = Palette.RED) { trusted.remove(fp); listMacs() }))
                }))
        }
    }
}
