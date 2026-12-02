package com.androidmac.client

import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import android.view.Gravity
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import androidx.appcompat.app.AlertDialog
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import com.androidmac.client.control.ControlClient
import com.androidmac.client.inputshare.InputShareService
import com.androidmac.client.security.Identity
import com.androidmac.client.security.Pairing
import com.androidmac.client.security.TrustedMacs
import com.androidmac.client.ui.*
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import org.json.JSONArray
import org.json.JSONObject
import rikka.shizuku.Shizuku
import kotlin.coroutines.resume

/**
 * Connects to MacTab's control channel with mode="inputshare" to trigger and inspect the Mac's
 * bundled Input Share module while letting the user leave the app and use Android natively.
 */
class InputShareActivity : AppCompatActivity() {
    private lateinit var host: String
    private var port: Int = 9000
    private lateinit var macName: String
    private lateinit var settings: ClientSettings
    private lateinit var trusted: TrustedMacs

    private lateinit var dot: View
    private lateinit var spinner: ProgressBar
    private lateinit var stateTitle: TextView
    private lateinit var stateDetail: TextView
    private lateinit var guideText: TextView
    private lateinit var actionsRow: LinearLayout

    private var connectionJob: Job? = null
    private var control: ControlClient? = null
    private var controlQueue: Channel<JSONObject>? = null
    private var pairDialog: AlertDialog? = null
    private var stopAck: CompletableDeferred<Unit>? = null

    private var currentState = "connecting"
    private var currentStatus = "맥에 연결하는 중…"
    private var currentDeviceLabel = ""
    private var currentTransport = ""
    private var transportReason = ""
    private var macTrusted = false
    private var pairedNow = false
    private var actionInFlight = false
    private var directEndpoint: InputShareService.DirectEndpoint? = null
    private val stateChangedListener: () -> Unit = { runOnUiThread { render() } }

    private val shizukuBinderListener = Shizuku.OnBinderReceivedListener {
        runOnUiThread { render() }
    }

    private val shizukuPermListener = Shizuku.OnRequestPermissionResultListener { reqCode, grantResult ->
        if (reqCode == 2041 && grantResult == PackageManager.PERMISSION_GRANTED) {
            InputShareService.start(this)
            connect("start")
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        host = intent.getStringExtra("host") ?: ""
        port = intent.getIntExtra("port", 9000)
        macName = intent.getStringExtra("name")?.ifEmpty { null } ?: host
        settings = ClientSettings(this)
        trusted = TrustedMacs(this)
        window.statusBarColor = Palette.BG
        window.navigationBarColor = Palette.BG

        val column = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(0, dp(28f), 0, dp(48f))
        }

        column.addView(LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            addView(iconButton(R.drawable.ic_back, Palette.TEXT, 48f) { finish() })
            addView(LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                addView(label(macName, 26f, bold = true))
                addView(label("인풋 쉐어 · $host:$port", 13f, Palette.MUTED))
            }, LinearLayout.LayoutParams(0, -2, 1f).apply { marginStart = dp(8f) })
        })

        dot = View(this).apply {
            background = GradientDrawable().apply { shape = GradientDrawable.OVAL; setColor(Palette.AMBER) }
        }
        spinner = ProgressBar(this).apply {
            indeterminateTintList = ColorStateList.valueOf(Palette.ACCENT)
        }
        stateTitle = label("맥에 연결 중…", 20f, bold = true)
        stateDetail = label("", 14f, Palette.MUTED).apply {
            setLineSpacing(dp(3f).toFloat(), 1f)
        }
        guideText = label("", 14f, Palette.TEXT).apply {
            setLineSpacing(dp(4f).toFloat(), 1f)
        }
        actionsRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.END
        }

        val statusCard = Card(this).apply {
            addView(LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                setPadding(dp(24f), dp(22f), dp(24f), dp(22f))
                addView(LinearLayout(context).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.CENTER_VERTICAL
                    addView(dot, LinearLayout.LayoutParams(dp(10f), dp(10f)))
                    addView(spinner, LinearLayout.LayoutParams(dp(18f), dp(18f)).apply { marginStart = dp(8f) })
                    addView(stateTitle, LinearLayout.LayoutParams(0, -2, 1f).apply { marginStart = dp(10f) })
                })
                addView(stateDetail, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(10f) })
                addView(View(context).apply { setBackgroundColor(Palette.LINE) },
                    LinearLayout.LayoutParams(-1, maxOf(1, dp(0.5f))).apply { topMargin = dp(18f); bottomMargin = dp(18f) })
                addView(guideText, LinearLayout.LayoutParams(-1, -2))
                addView(actionsRow, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(22f) })
            })
        }
        column.addView(statusCard, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(24f) })

        setContentView(ScrollView(this).apply {
            setBackgroundColor(Palette.BG)
            addView(FrameLayout(context).apply {
                addView(column, FrameLayout.LayoutParams(minOf(dp(640f), resources.displayMetrics.widthPixels - dp(40f)), -2, Gravity.CENTER_HORIZONTAL))
            })
        })
        render()
        Shizuku.addBinderReceivedListenerSticky(shizukuBinderListener)
        Shizuku.addRequestPermissionResultListener(shizukuPermListener)
        InputShareService.onStateChanged = stateChangedListener
    }

    override fun onStart() {
        super.onStart()
        if (!actionInFlight) {
            // Re-entering from Home/Settings: inspect state cleanly without restarting an already active session.
            val action = if (currentState == "ready") "status" else "start"
            connect(action)
        }
    }

    override fun onStop() {
        closeConnection(sendBye = true)
        super.onStop()
    }

    override fun onDestroy() {
        Shizuku.removeBinderReceivedListener(shizukuBinderListener)
        Shizuku.removeRequestPermissionResultListener(shizukuPermListener)
        if (InputShareService.onStateChanged === stateChangedListener) {
            InputShareService.onStateChanged = null
        }
        pairDialog?.dismiss()
        closeConnection(sendBye = false)
        super.onDestroy()
    }

    private suspend fun ensureDirectServiceReady(): InputShareService.DirectEndpoint? {
        if (!InputShareService.hasShizukuPermission()) return null
        InputShareService.start(this)
        repeat(50) {
            if (InputShareService.isRunning && InputShareService.listenPort > 0 &&
                InputShareService.workerReady && InputShareService.workerFingerprint.length == 64) {
                return withContext(Dispatchers.IO) { InputShareService.issueEndpoint() }
            }
            delay(60)
        }
        return withContext(Dispatchers.IO) { InputShareService.issueEndpoint() }
    }

    private fun connect(initialAction: String) {
        if (host.isEmpty()) {
            applyState("error", "잘못된 맥 주소", "맥 주소가 비어 있습니다.")
            return
        }
        closeConnection(sendBye = false)
        macTrusted = false
        pairedNow = false
        applyState(
            if (initialAction == "start") "connecting" else currentState,
            if (initialAction == "start") "맥에서 인풋 쉐어를 준비하는 중…" else "인풋 쉐어 상태를 확인하는 중…"
        )
        val tabNonce = Pairing.nonce()
        connectionJob = lifecycleScope.launch {
            val client = ControlClient()
            val queue = Channel<JSONObject>(32)
            control = client
            controlQueue = queue
            try {
                withContext(Dispatchers.IO) { client.connect(host, port) }
                macTrusted = trusted.contains(client.macFingerprint)
                // Only issue & attach a short-lived direct TLS token for an already-trusted Mac.
                // Unpaired Macs receive it strictly after both sides approve pairing ("paired").
                directEndpoint = if (macTrusted && initialAction == "start") {
                    ensureDirectServiceReady()
                } else {
                    null
                }
                applyState(
                    "connecting",
                    if (macTrusted) "맥과 연결 중…" else "페어링 중 · 맥과 태블릿의 코드를 확인해 주세요"
                )
                launch(Dispatchers.IO) {
                    try {
                        for (m in queue) client.send(m)
                    } catch (_: Exception) {
                    }
                }
                sendControl(helloJson(tabNonce, !macTrusted, initialAction, includeDirect = macTrusted))
                launch {
                    while (true) {
                        delay(2000)
                        sendControl(JSONObject().put("type", "heartbeat"))
                    }
                }
                launch {
                    while (true) {
                        delay(if (currentState == "ready") 2500 else 1100)
                        if (currentState == "starting" || (currentState == "ready" && !actionInFlight)) {
                            sendControl(JSONObject().put("type", "inputShareCommand").put("command", "status"))
                        }
                    }
                }
                while (true) {
                    val m = withContext(Dispatchers.IO) { client.read() }
                    handleMessage(client, m, tabNonce)
                }
            } catch (e: Exception) {
                if (e is kotlinx.coroutines.CancellationException) return@launch
                applyState("error", "맥과 연결할 수 없습니다", e.message ?: "연결이 끊어졌습니다.")
            } finally {
                queue.close()
                withContext(Dispatchers.IO) { client.close() }
                if (control === client) {
                    control = null
                    controlQueue = null
                }
            }
        }
    }

    private fun directJson(ep: InputShareService.DirectEndpoint): JSONObject = JSONObject()
        .put("port", ep.port)
        .put("fingerprint", ep.fingerprint)
        .put("serverFingerprint", ep.serverFingerprint)
        .put("token", ep.token)

    private fun helloJson(tabNonce: ByteArray, pairRequest: Boolean, action: String, includeDirect: Boolean = false): JSONObject {
        val dm = resources.displayMetrics
        val commit = android.util.Base64.encodeToString(Pairing.commit(tabNonce), android.util.Base64.NO_WRAP)
        val obj = JSONObject()
            .put("type", "hello")
            .put("proto", 2)
            .put("device", Build.MODEL)
            .put("app", "0.1.0")
            .put("mode", "inputshare")
            .put("inputShareAction", action)
            .put("pairCommit", commit)
            .put("pairRequest", pairRequest)
            .put("panel", JSONObject().put("width", dm.widthPixels).put("height", dm.heightPixels)
                .put("refreshRates", JSONArray().put(120)).put("currentRefresh", 120))
            .put("decoders", JSONArray())
            .put("videoPort", 0)
            .put("input", JSONObject().put("stylus", false).put("pressure", false).put("tilt", false).put("hover", false).put("buttons", 0))
        if (includeDirect && action == "start") {
            directEndpoint?.let { ep ->
                obj.put("inputShareDirect", directJson(ep))
            }
        }
        return obj
    }

    private suspend fun handleMessage(client: ControlClient, m: JSONObject, tabNonce: ByteArray) {
        when (m.optString("type")) {
            "pair" -> {
                val macNonce = android.util.Base64.decode(m.getString("nonce"), android.util.Base64.DEFAULT)
                sendControl(JSONObject().put("type", "pairReveal")
                    .put("nonce", android.util.Base64.encodeToString(tabNonce, android.util.Base64.NO_WRAP)))
                val code = withContext(Dispatchers.Default) {
                    Pairing.code(client.macFingerprint, Identity.fingerprint, macNonce, tabNonce)
                }
                lifecycleScope.launch {
                    val ok = confirmPairing(code)
                    sendControl(JSONObject().put("type", "pairConfirm").put("accept", ok))
                    if (ok) applyState("connecting", "맥에서 같은 코드를 승인해 주세요")
                    else {
                        closeConnection(sendBye = false)
                        applyState("error", "페어링이 취소됐습니다", "다시 연결하려면 아래 버튼을 누르세요.")
                    }
                }
            }
            "paired" -> {
                trusted.add(client.macFingerprint, macName)
                pairedNow = true
                // Now that both sides approved pairing, issue a fresh short-lived direct TLS token.
                lifecycleScope.launch {
                    val ep = ensureDirectServiceReady()
                    if (ep != null) {
                        directEndpoint = ep
                        sendControl(
                            JSONObject()
                                .put("type", "inputShareCommand")
                                .put("command", "start")
                                .put("inputShareDirect", directJson(ep))
                        )
                    }
                }
            }
            "inputShare" -> {
                check(macTrusted || pairedNow) { "페어링되지 않은 맥입니다" }
                val state = m.optString("state", "starting")
                val status = m.optString("status", "")
                val message = m.optString("message", status)
                val deviceLabel = m.optString("deviceLabel", "")
                val routeChanged = deviceLabel != currentDeviceLabel || currentTransport != m.optString("transport") ||
                    transportReason != m.optString("transportReason")
                currentDeviceLabel = deviceLabel
                currentTransport = m.optString("transport")
                transportReason = m.optString("transportReason")
                if (!actionInFlight && m.optBoolean("directRecovery") && state != "stopped" &&
                    (macTrusted || pairedNow)) {
                    InputShareService.rememberRecoveryHost(this, host, port, client.macFingerprint)
                    if (!InputShareService.isRunning && InputShareService.hasShizukuPermission()) InputShareService.start(this)
                }
                if (state == "stopped") {
                    stopAck?.complete(Unit)
                }
                if (routeChanged || state != currentState || message.ifEmpty { status } != currentStatus) applyState(state, status, message)
            }
            "heartbeat" -> Unit
            "bye" -> {
                val reason = m.optString("reason")
                if (reason == "replaced") finish()
                else applyState("error", "연결이 종료됐습니다", reason.ifEmpty { "맥에서 연결을 끊었습니다." })
            }
            "error" -> {
                applyState("error", "맥 오류: ${m.optString("code")}", m.optString("message"))
            }
        }
    }

    private fun sendControl(msg: JSONObject) {
        controlQueue?.trySend(msg)
    }

    private fun closeConnection(sendBye: Boolean) {
        if (sendBye) {
            controlQueue?.trySend(JSONObject().put("type", "bye").put("reason", "done"))
        }
        connectionJob?.cancel()
        connectionJob = null
        controlQueue?.close()
        controlQueue = null
        control?.close()
        control = null
    }

    private fun stopInputShareAndRun(thenSwitchToDisplay: Boolean) {
        if (actionInFlight) return
        actionInFlight = true
        InputShareService.stop(this)
        directEndpoint = null
        val ack = CompletableDeferred<Unit>()
        stopAck = ack
        applyState("connecting", "인풋 쉐어를 중지하는 중…")

        lifecycleScope.launch {
            val activeQueue = controlQueue
            if (activeQueue != null) {
                activeQueue.trySend(JSONObject().put("type", "inputShareCommand").put("command", "stop"))
                withTimeoutOrNull(1800) { ack.await() }
            } else {
                // Connection wasn't open; send a short one-shot stop command on IO.
                withContext(Dispatchers.IO) {
                    runCatching {
                        val c = ControlClient()
                        c.connect(host, port)
                        if (trusted.contains(c.macFingerprint)) {
                            c.send(helloJson(Pairing.nonce(), false, "stop"))
                            c.read()
                        }
                        c.close()
                    }
                }
            }
            stopAck = null
            closeConnection(sendBye = true)
            if (thenSwitchToDisplay) {
                settings.connectionMode = "display"
                startActivity(Intent(this@InputShareActivity, DisplayActivity::class.java)
                    .putExtra("host", host).putExtra("port", port).putExtra("name", macName))
            }
            finish()
        }
    }

    private fun openDeveloperSettings() {
        val devIntent = Intent(Settings.ACTION_APPLICATION_DEVELOPMENT_SETTINGS)
        if (devIntent.resolveActivity(packageManager) != null) {
            startActivity(devIntent)
        } else {
            startActivity(Intent(Settings.ACTION_SETTINGS))
        }
    }

    private fun applyState(state: String, status: String, detail: String = "") {
        currentState = state
        currentStatus = if (detail.isNotEmpty()) detail else status
        render()
    }

    private fun render() {
        val dotColor = when (currentState) {
            "ready" -> Palette.GREEN
            "connecting", "starting" -> Palette.AMBER
            else -> Palette.RED
        }
        (dot.background as? GradientDrawable)?.setColor(dotColor)
        spinner.visibility = if (currentState == "connecting" || currentState == "starting") View.VISIBLE else View.GONE

        stateTitle.text = when (currentState) {
            "ready" -> "인풋 쉐어 연결됨"
            "connecting", "starting" -> "인풋 쉐어 준비 중…"
            "need_adb" -> "ADB 연결이 필요합니다"
            "need_permission" -> "맥 권한 확인이 필요합니다"
            "stopped" -> "인풋 쉐어 중지됨"
            else -> "연결 문제"
        }

        val needsShizukuPerm = InputShareService.isShizukuAvailable() && !InputShareService.hasShizukuPermission()
        val statusSummary = buildString {
            if (currentStatus.isNotEmpty()) append(currentStatus)
            if (currentDeviceLabel.isNotEmpty()) {
                if (isNotEmpty()) append("\n")
                append("연결 기기: ").append(currentDeviceLabel)
            }
            if (isNotEmpty()) append("\n")
            val route = when {
                currentState == "ready" && InputShareService.directConnected && currentTransport != "adb" -> "직접 TLS (Shizuku)"
                currentState == "ready" && (currentTransport == "adb" || currentDeviceLabel.contains("ADB")) -> "ADB 폴백"
                currentState == "ready" && currentTransport == "direct" -> "직접 연결 상태 확인 중"
                else -> "연결 상태 확인 중"
            }
            append("전송 경로: ").append(route)
            if (transportReason.isNotEmpty()) append("\n최근 경로 변경: ").append(transportReason)
        }
        stateDetail.text = statusSummary.ifEmpty { "상태를 확인하는 중입니다." }

        guideText.text = when (currentState) {
            "ready" -> {
                if (InputShareService.directConnected && currentTransport != "adb") {
                    "직접 TLS (Shizuku)로 연결되어 있습니다. 홈 화면으로 나가거나 다른 앱을 열어도 맥의 키보드·마우스·트랙패드로 조작할 수 있습니다.\n장시간 사용 시 설정 → 애플리케이션 → MacTab → 배터리를 '제한 없음'으로 두면 안정적입니다."
                } else if (needsShizukuPerm) {
                    "Shizuku 권한이 필요합니다. 아래 [Shizuku 권한 허용]을 누르면 무선 ADB 없이 더 빠른 직접 TLS로 전환됩니다."
                } else {
                    "이제 홈 화면으로 나가거나 다른 앱을 열어도 맥의 키보드·마우스·트랙패드로 조작할 수 있습니다.\n맥 화면 가장자리에서 커서를 넘겨 주세요."
                }
            }
            "connecting", "starting" -> "맥에서 인풋 쉐어 보조 모듈을 실행하고 갤럭시 탭과 연결하고 있습니다."
            "need_adb" -> {
                if (needsShizukuPerm) {
                    "Shizuku가 실행 중입니다. 아래 [Shizuku 권한 허용]을 누르면 무선 ADB 없이 직접 TLS로 연결할 수 있습니다.\n(또는 USB/무선 디버깅 ADB 폴백을 사용할 수 있습니다.)"
                } else {
                    "직접 TLS(Shizuku)를 사용할 수 없어 ADB 폴백 연결이 필요합니다.\n\n1. Shizuku 실행 후 권한 허용 (권장), 또는\n2. 설정 → 개발자 옵션 → 무선 디버깅 켜기 / USB 케이블 연결 후 [다시 연결]"
                }
            }
            "need_permission" -> "맥의 시스템 설정 → 개인정보 보호 및 보안 → 손쉬운 사용에서 'MacTab 입력 공유'를 허용한 뒤 [상태 다시 확인]을 눌러 주세요."
            "stopped" -> "인풋 쉐어가 중지되어 있습니다. 다시 시작하거나 모니터 연결로 전환할 수 있습니다."
            else -> "맥에서 MacTab이 실행 중인지 확인한 뒤 다시 연결해 보세요."
        }

        actionsRow.removeAllViews()
        fun addAction(title: String, filled: Boolean = false, color: Int = Palette.ACCENT, onClick: () -> Unit) {
            actionsRow.addView(pillButton(title, filled, color, onClick), LinearLayout.LayoutParams(-2, -2).apply {
                if (actionsRow.childCount > 0) marginStart = dp(10f)
            })
        }

        when (currentState) {
            "ready" -> {
                if (needsShizukuPerm) {
                    addAction("Shizuku 권한 허용", filled = true) {
                        runCatching { Shizuku.requestPermission(2041) }
                    }
                    addAction("인풋 쉐어 중지", color = Palette.RED) { stopInputShareAndRun(thenSwitchToDisplay = false) }
                    addAction("홈으로 나가기") { moveTaskToBack(true) }
                } else {
                    addAction("모니터로 전환") { stopInputShareAndRun(thenSwitchToDisplay = true) }
                    addAction("인풋 쉐어 중지", color = Palette.RED) { stopInputShareAndRun(thenSwitchToDisplay = false) }
                    addAction("홈으로 나가기", filled = true) { moveTaskToBack(true) }
                }
            }
            "need_adb" -> {
                addAction("모니터로 전환") { stopInputShareAndRun(thenSwitchToDisplay = true) }
                if (needsShizukuPerm) {
                    addAction("Shizuku 권한 허용", filled = true) {
                        runCatching { Shizuku.requestPermission(2041) }
                    }
                } else {
                    addAction("개발자 설정 열기") { openDeveloperSettings() }
                    addAction("다시 연결", filled = true) { connect("start") }
                }
            }
            "need_permission" -> {
                addAction("모니터로 전환") { stopInputShareAndRun(thenSwitchToDisplay = true) }
                if (needsShizukuPerm) {
                    addAction("Shizuku 권한 허용") { runCatching { Shizuku.requestPermission(2041) } }
                }
                addAction("상태 다시 확인", filled = true) { connect("start") }
            }
            "connecting", "starting" -> {
                if (needsShizukuPerm) {
                    addAction("Shizuku 권한 허용", filled = true) {
                        runCatching { Shizuku.requestPermission(2041) }
                    }
                }
                addAction("취소") { stopInputShareAndRun(thenSwitchToDisplay = false) }
            }
            else -> {
                if (needsShizukuPerm) {
                    addAction("Shizuku 권한 허용", filled = true) {
                        runCatching { Shizuku.requestPermission(2041) }
                    }
                } else {
                    addAction("모니터로 전환") { stopInputShareAndRun(thenSwitchToDisplay = true) }
                }
                addAction("돌아가기") { finish() }
                addAction("다시 연결", filled = !needsShizukuPerm) { connect("start") }
            }
        }
    }

    private suspend fun confirmPairing(code: String): Boolean = suspendCancellableCoroutine { c ->
        pairDialog = cardDialog("맥과 페어링", listOf(
            label("맥에 표시된 코드와 같은지 확인해 주세요.", 15f, Palette.MUTED),
            pairingCode(code),
            label("같으면 양쪽에서 모두 승인합니다. 한 번 페어링하면 다음부터는 묻지 않습니다.", 13f, Palette.MUTED)
                .apply { setLineSpacing(dp(2f).toFloat(), 1f) },
        ), listOf(
            DialogAction("취소") { if (c.isActive) c.resume(false) },
            DialogAction("코드가 같음", main = true) { if (c.isActive) c.resume(true) },
        ), onDismiss = { if (c.isActive) c.resume(false) }, cancelable = false)
        c.invokeOnCancellation { pairDialog?.dismiss() }
    }
}
