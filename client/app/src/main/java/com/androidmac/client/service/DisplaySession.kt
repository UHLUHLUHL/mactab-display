package com.androidmac.client.service

import android.content.Context
import android.media.MediaCodec
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager
import android.view.InputDevice
import android.view.MotionEvent
import android.view.Surface
import com.androidmac.client.control.ControlClient
import com.androidmac.client.input.InputGate
import com.androidmac.client.input.PenInput
import com.androidmac.client.protocol.*
import com.androidmac.client.touch.TouchSender
import com.androidmac.client.video.*
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import org.json.JSONArray
import org.json.JSONObject
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress

/** Foreground activity owns the session. Leaving it resets input and closes all sockets. */
class DisplaySession(private val context: Context, private val listener: Listener) {
    interface Listener {
        fun panel(): JSONObject
        suspend fun prepare(config: DisplayConfig): Surface
        fun status(text: String)
        fun failed(message: String)
        fun panelRate(): Float
    }
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val control = ControlClient()
    private val input = TouchSender()
    private val controlQueue = Channel<JSONObject>(64)
    private val inputQueue = Channel<ByteArray>(1024)
    private var video: UdpReceiver? = null
    private var ping: DatagramSocket? = null
    private var decoder: VideoDecoder? = null
    @Volatile private var assembler: FrameAssembler? = null
    @Volatile private var session: SessionInfo? = null
    @Volatile private var config: DisplayConfig? = null
    private var pending: DisplayConfig? = null
    private var preparing = false
    private val gate = InputGate()
    private var wifiLock: WifiManager.WifiLock? = null
    private var active = false
    @Volatile private var closed = false
    private var lastHeartbeatUs = 0L
    @Volatile private var lastKeyRequestUs = 0L
    @Volatile private var receivedFrames = 0L
    @Volatile private var receivedPackets = 0L
    @Volatile private var lostPackets = 0L
    private var packetHigh: Long? = null
    private val packetMissing = LinkedHashSet<Long>()
    private var offsetUs: Long? = null
    private var uncertaintyUs: Long? = null
    private val clockSamples = ArrayDeque<Triple<Long, Long, Long>>()
    private val outstandingPings = LinkedHashSet<Long>()

    val pen = PenInput(::sendInput, { if (pending != null && !preparing) preparePending() },
        { ms, f -> scope.launch { delay(ms); f() } })

    fun start(host: String, port: Int) {
        scope.launch {
            try {
                listener.status("맥에서 연결을 승인해 주세요")
                val address = withContext(Dispatchers.IO) { InetAddress.getByName(host) }
                val receiver = withContext(Dispatchers.IO) { UdpReceiver() }; video = receiver
                withContext(Dispatchers.IO) { control.connect(host, port) }
                scope.launch(Dispatchers.IO) { try { for (m in controlQueue) control.send(m) } catch (e: Exception) { fail(e) } }
                val panel = listener.panel()
                val hello = withContext(Dispatchers.Default) { hello(receiver.port, panel) }
                sendControl(hello)
                scope.launch(Dispatchers.IO) {
                    try { while (!closed) { val m = control.read(); withContext(Dispatchers.Main) { handle(m, host, address) } } }
                    catch (e: Exception) { fail(e) }
                }
                // Approval may take longer than the runtime heartbeat interval.
                delay(90_000)
                if (session == null) error("맥의 연결 승인을 기다리다 시간이 초과됐습니다")
            } catch (e: Exception) { fail(e) }
        }
    }

    private fun hello(port: Int, panel: JSONObject): JSONObject {
        val devices = InputDevice.getDeviceIds().asSequence().mapNotNull(InputDevice::getDevice).filter {
            it.supportsSource(InputDevice.SOURCE_STYLUS)
        }.toList()
        fun hasAxis(axis: Int) = devices.any { it.getMotionRange(axis, InputDevice.SOURCE_STYLUS) != null }
        return JSONObject().put("type", "hello").put("proto", 2).put("device", Build.MODEL).put("app", "0.1.0")
            .put("panel", panel).put("decoders", CodecCatalog.hello()).put("videoPort", port)
            .put("input", JSONObject().put("stylus", devices.isNotEmpty()).put("pressure", hasAxis(MotionEvent.AXIS_PRESSURE))
                .put("tilt", hasAxis(MotionEvent.AXIS_TILT)).put("hover", hasAxis(MotionEvent.AXIS_DISTANCE))
                .put("buttons", 0)) // No public capability query proves stylus buttons; actual events are still forwarded.
    }

    private suspend fun handle(m: JSONObject, host: String, address: InetAddress) {
        when (m.optString("type")) {
            "session" -> {
                check(session == null) { "중복 세션" }
                val s = SessionInfo.parse(m); session = s
                pen.sessionId = s.id
                withContext(Dispatchers.IO) { input.connect(host, s.inputTcp) }
                scope.launch(Dispatchers.IO) { try { for (bytes in inputQueue) input.send(bytes) } catch (e: Exception) { fail(e) } }
                acquireWifiLock()
                scope.launch(Dispatchers.IO) {
                    try { video!!.receive(address, { packet, now ->
                        val a = assembler
                        if (packet.sessionId == s.id) { countPacket(packet.packetSeq); a?.accept(packet, now) }
                    }, { now -> assembler?.poll(now) }) } catch (e: Exception) { fail(e) }
                }
                startClock(address, s)
                lastHeartbeatUs = UptimeClock.nowUs()
                startHeartbeat()
                offer(s.config)
            }
            "configure" -> {
                check(m.getLong("sessionId") == session?.id) { "다른 세션의 구성" }
                check(!preparing && pending == null && active) { "구성 전환이 이미 진행 중입니다" }
                offer(DisplayConfig.parse(m))
            }
            "active" -> {
                val c = config ?: error("ready 이전에 active를 받았습니다")
                check(m.getInt("configId") == c.id && !active) { "구성 번호가 맞지 않는 active" }
                if (m.optBoolean("inputReset", false)) pen.clearLocal()
                active = true; gate.activate(c.id); syncInput()
                if (c.hasVideo) requestKeyframe("initial_idr")
            }
            "heartbeat" -> lastHeartbeatUs = UptimeClock.nowUs()
            "bye" -> fail(IllegalStateException("맥에서 연결을 종료했습니다"))
            "error" -> fail(IllegalStateException("${m.optString("code")}: ${m.optString("message")}"))
            else -> sendControl(JSONObject().put("type", "error").put("code", "unknown_type").put("message", m.optString("type")))
        }
    }

    private fun offer(c: DisplayConfig) {
        check(c.id != config?.id) { "구성 번호를 재사용할 수 없습니다" }
        pending = c
        if (!pen.contact) preparePending() else listener.status("획을 마치면 화면 설정을 적용합니다")
    }
    private fun preparePending() {
        val c = pending ?: return
        if (preparing) return
        preparing = true; pending = null; active = false
        pen.pause(); gate.prepare(c.id, c.hasVideo)
        scope.launch {
            try {
                assembler = null; decoder?.stopAndWait(); decoder = null
                config = c; pen.configId = c.id
                val surface = listener.prepare(c)
                if (c.hasVideo) {
                    val d = VideoDecoder(c, surface, {
                        scope.launch { if (config?.id == c.id) { gate.rendered(c.id); syncInput() } }
                    }, { reason -> assembler?.recover(reason) }, ::fail)
                    decoder = d
                    d.start()
                    assembler = FrameAssembler(session!!.id, c.id, {
                        receivedFrames++; d.submit(it)
                    }, ::requestKeyframe)
                }
                sendControl(JSONObject().put("type", "ready").put("configId", c.id).put("lastStateSeq", pen.lastStateSeq))
                listener.status("맥의 전환 완료를 기다리는 중")
                preparing = false
                val id = c.id
                scope.launch { delay(5000); if (!closed && config?.id == id && !active) fail(IllegalStateException("active 응답 시간이 초과됐습니다")) }
            } catch (e: Exception) {
                sendControl(JSONObject().put("type", "error").put("code", "unsupported_config").put("message", e.message))
                fail(e)
            }
        }
    }
    private fun syncInput() {
        val wasEnabled = pen.enabled
        pen.enabled = gate.enabled
        if (pen.enabled && !wasEnabled) listener.status(if (config?.hasVideo == true) "화면 연결됨" else "펜 타블렛 · 맥 화면을 보며 그리세요")
    }
    private fun sendInput(bytes: ByteArray) {
        if (!closed && inputQueue.trySend(bytes).isFailure) fail(IllegalStateException("입력 전송이 밀려 연결을 종료했습니다"))
    }
    private fun sendControl(m: JSONObject) {
        if (!closed && controlQueue.trySend(m).isFailure) fail(IllegalStateException("제어 전송 대기열이 가득 찼습니다"))
    }
    @Synchronized private fun requestKeyframe(reason: String) {
        val c = config ?: return
        if (!c.hasVideo || closed) return
        val now = UptimeClock.nowUs()
        if (now - lastKeyRequestUs < 200_000) return
        lastKeyRequestUs = now
        sendControl(JSONObject().put("type", "keyframeRequest").put("configId", c.id)
            .put("lastGoodFrameId", assembler?.lastGoodFrameId ?: 0).put("reason", reason))
    }
    private fun countPacket(seq: Long) {
        receivedPackets++
        val high = packetHigh
        if (high == null) { packetHigh = seq; return }
        val delta = (seq - high) and 0xffffffffL
        if (delta in 1..0x7fffffffL) {
            lostPackets += delta - 1
            for (i in 1..minOf(delta - 1, 4096)) packetMissing.add((high + i) and 0xffffffffL)
            while (packetMissing.size > 4096) packetMissing.remove(packetMissing.first())
            packetHigh = seq
        } else if (packetMissing.remove(seq)) lostPackets--
    }
    private fun startHeartbeat() = scope.launch {
        var prevRx = receivedFrames; var prevDecoded = 0L; var prevRendered = 0L
        var previousUs = UptimeClock.nowUs()
        while (!closed) {
            delay(1000)
            val now = UptimeClock.nowUs()
            if (now - lastHeartbeatUs > 3_000_000) { fail(IllegalStateException("맥의 응답이 3초 동안 없습니다")); break }
            sendControl(JSONObject().put("type", "heartbeat").put("t", now))
            val d = decoder; val seconds = (now - previousUs) / 1_000_000.0
            val decoded = d?.decodedFrames ?: 0; val rendered = d?.renderedFrames ?: 0
            val stats = JSONObject().put("type", "stats").put("configId", config?.id ?: 0)
                .put("receiveFps", (receivedFrames - prevRx) / seconds)
                .put("decodeFps", maxOf(0, decoded - prevDecoded) / seconds)
                .put("displayFps", maxOf(0, rendered - prevRendered) / seconds)
                .put("lostPackets", lostPackets).put("receivedPackets", receivedPackets)
                .put("deadlineFrames", assembler?.lostFrames ?: 0).put("decoderQueue", d?.queueDepth ?: 0)
                .put("panelHz", listener.panelRate()).put("thermalStatus", context.getSystemService(PowerManager::class.java).currentThermalStatus)
                .put("wifiLowLatencyLockHeld", wifiLock?.isHeld == true).put("apiLevel", Build.VERSION.SDK_INT)
            offsetUs?.let { stats.put("clockOffsetUs", it).put("clockUncertaintyUs", uncertaintyUs) }
            sendControl(stats)
            if (gate.enabled && config?.hasVideo == true) listener.status("${config!!.width}×${config!!.height} · ${config!!.fps}fps 요청 · 표시 ${stats.getDouble("displayFps").toInt()}fps · 패널 ${listener.panelRate().toInt()}Hz")
            prevRx = receivedFrames; prevDecoded = decoded; prevRendered = rendered; previousUs = now
            if (active && assembler?.waitingForIdr == true) requestKeyframe("waiting_idr")
        }
    }
    private fun startClock(address: InetAddress, s: SessionInfo) {
        val socket = DatagramSocket().apply { connect(address, s.inputUdp) }; ping = socket
        scope.launch(Dispatchers.IO) {
            try {
                val bytes = ByteArray(64); val datagram = DatagramPacket(bytes, bytes.size)
                while (!closed) {
                    datagram.length = bytes.size; socket.receive(datagram)
                    val t4 = UptimeClock.nowUs()
                    if (datagram.length != 36) continue
                    val pong = try { ClockPong.parse(bytes, datagram.length) } catch (_: IllegalArgumentException) { continue }
                    if (pong.sessionId != s.id) continue
                    val t1 = pong.t1; val t2 = pong.t2; val t3 = pong.t3
                    withContext(Dispatchers.Main) {
                        if (outstandingPings.remove(t1)) {
                            val rtt = (t4 - t1) - (t3 - t2)
                            if (rtt >= 0 && t3 >= t2) {
                                clockSamples.add(Triple(t4, rtt, ((t2 - t1) + (t3 - t4)) / 2))
                                while (clockSamples.isNotEmpty() && t4 - clockSamples.first().first > 30_000_000) clockSamples.removeFirst()
                                val best = clockSamples.minBy { it.second }; offsetUs = best.third; uncertaintyUs = best.second / 2
                            }
                        }
                    }
                }
            } catch (e: Exception) { if (!closed) android.util.Log.w("MacTab", "Clock probe unavailable", e) }
        }
        scope.launch {
            var count = 0
            while (!closed) {
                val id = config?.id ?: s.config.id; val t = UptimeClock.nowUs()
                outstandingPings.add(t); while (outstandingPings.size > 32) outstandingPings.remove(outstandingPings.first())
                val bytes = InputPacket.ping(s.id, id, t)
                withContext(Dispatchers.IO) { runCatching { socket.send(DatagramPacket(bytes, bytes.size)) } }
                count++; delay(if (count < 10) 50 else 1000)
            }
        }
    }
    private fun acquireWifiLock() {
        runCatching {
            wifiLock = context.applicationContext.getSystemService(WifiManager::class.java)
                .createWifiLock(WifiManager.WIFI_MODE_FULL_LOW_LATENCY, "MacTab-session").apply { setReferenceCounted(false); acquire() }
        }
    }
    private fun fail(t: Throwable) {
        if (t is CancellationException || closed) return
        scope.launch { if (!closed) { listener.failed(t.message ?: "연결 오류"); close() } }
    }
    fun close() {
        if (closed) return
        // The normal exit gives the FIFO reset a bounded chance to reach the peer. Closing control
        // is the final release mechanism if the input socket is blocked.
        pen.reset(); gate.close(); closed = true
        inputQueue.close(); controlQueue.close()
        decoder?.stop(); decoder = null; assembler = null
        video?.close(); ping?.close()
        runCatching { wifiLock?.release() }; wifiLock = null
        scope.launch {
            delay(100)
            input.close(); control.close(); scope.cancel()
        }
    }
}
