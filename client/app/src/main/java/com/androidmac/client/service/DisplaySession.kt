package com.androidmac.client.service

import android.content.Context
import android.media.MediaCodec
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager
import android.os.Process
import android.util.Log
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
        /** Shows the pairing [code] and returns whether the user confirmed it matches the Mac's. */
        suspend fun confirmPairing(code: String): Boolean
        /** Once a second while video runs. */
        fun info(info: com.androidmac.client.ui.LinkInfo)
        /** The Mac ended the session to start a new one (its mode changed). */
        /** The link dropped or the Mac's settings changed: start a new session. [why] is shown meanwhile. */
        fun reconnect(why: String)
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
    private val trusted = com.androidmac.client.security.TrustedMacs(context)
    private val tabNonce = com.androidmac.client.security.Pairing.nonce()
    private var macTrusted = false
    private var pairedNow = false
    private var wifiLock: WifiManager.WifiLock? = null
    private var active = false
    /** The tablet's orientation, and what the Mac's monitor was last told (it starts landscape). */
    private var wantPortrait = false
    private var macPortrait = false
    fun setOrientation(portrait: Boolean) { wantPortrait = portrait; syncOrientation() }
    private fun syncOrientation() {
        if (closed || session == null || !active || wantPortrait == macPortrait) return
        macPortrait = wantPortrait
        sendControl(JSONObject().put("type", "orientation").put("portrait", wantPortrait))
    }
    @Volatile private var closed = false
    private var lastHeartbeatUs = 0L
    private val keyThrottle = KeyframeThrottle()
    @Volatile private var receivedFrames = 0L
    @Volatile private var receivedPackets = 0L
    @Volatile private var lostPackets = 0L
    private var packetHigh: Long? = null
    private val packetMissing = LinkedHashSet<Long>()
    @Volatile private var offsetUs: Long? = null
    /** Mac capture → frame assembled, in µs on the Mac clock (needs the clock offset). */
    private val arrivalLatency = com.androidmac.client.video.LatencyWindow()
    private var uncertaintyUs: Long? = null
    private var lastRttUs: Long? = null
    private val clockSamples = ArrayDeque<Triple<Long, Long, Long>>()
    private val outstandingPings = LinkedHashSet<Long>()

    val pen = PenInput(::sendInput, { if (pending != null && !preparing) preparePending() },
        { ms, f -> scope.launch { delay(ms); f() } })
    val finger = com.androidmac.client.input.FingerInput(::sendInput,
        android.view.ViewConfiguration.get(context).scaledTouchSlop.toFloat(), pen::nearAt,
        { ms, f -> scope.launch { delay(ms); f() } })

    private val fingerAllowed = com.androidmac.client.ClientSettings(context).fingerGestures
    init { AlignControl.use(PresentPolicy.forSetting(com.androidmac.client.ClientSettings(context).presentMode)) }
    private var macName = ""

    /** [name] is the Mac's mDNS name, kept with its fingerprint when pairing. */
    fun start(host: String, port: Int, name: String = "") {
        macName = name.ifEmpty { host }
        scope.launch {
            try {
                listener.status("맥에서 연결을 승인해 주세요")
                val address = withContext(Dispatchers.IO) { InetAddress.getByName(host) }
                val receiver = withContext(Dispatchers.IO) { UdpReceiver() }; video = receiver
                withContext(Dispatchers.IO) { control.connect(host, port) }
                macTrusted = trusted.contains(control.macFingerprint)
                listener.status(if (macTrusted) "연결 중" else "페어링 중 · 맥과 태블릿에 같은 코드가 보이는지 확인해 주세요")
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
        val commit = android.util.Base64.encodeToString(com.androidmac.client.security.Pairing.commit(tabNonce), android.util.Base64.NO_WRAP)
        return JSONObject().put("type", "hello").put("proto", 2).put("device", Build.MODEL).put("app", "0.1.0")
            .put("pairCommit", commit).put("pairRequest", !macTrusted)
            .put("panel", panel).put("decoders", CodecCatalog.hello()).put("videoPort", port)
            .put("input", JSONObject().put("stylus", devices.isNotEmpty()).put("pressure", hasAxis(MotionEvent.AXIS_PRESSURE))
                .put("tilt", hasAxis(MotionEvent.AXIS_TILT)).put("hover", hasAxis(MotionEvent.AXIS_DISTANCE))
                .put("buttons", 0)) // No public capability query proves stylus buttons; actual events are still forwarded.
    }

    private suspend fun handle(m: JSONObject, host: String, address: InetAddress) {
        when (m.optString("type")) {
            "pair" -> {
                val macNonce = android.util.Base64.decode(m.getString("nonce"), android.util.Base64.DEFAULT)
                sendControl(JSONObject().put("type", "pairReveal")
                    .put("nonce", android.util.Base64.encodeToString(tabNonce, android.util.Base64.NO_WRAP)))
                val code = withContext(Dispatchers.Default) {
                    com.androidmac.client.security.Pairing.code(control.macFingerprint,
                        com.androidmac.client.security.Identity.fingerprint, macNonce, tabNonce)
                }
                // Not awaited here: a refusal from the Mac must still be read while the dialog is open.
                scope.launch {
                    val ok = listener.confirmPairing(code)
                    sendControl(JSONObject().put("type", "pairConfirm").put("accept", ok))
                    if (ok) listener.status("맥에서 같은 코드를 승인해 주세요") else fail(IllegalStateException("페어링을 취소했습니다"))
                }
            }
            "paired" -> {
                trusted.add(control.macFingerprint, macName); pairedNow = true
            }
            "session" -> {
                check(session == null) { "중복 세션" }
                // A Mac this tablet never paired with must not get pen input or show a screen.
                check(macTrusted || pairedNow) { "페어링되지 않은 맥입니다" }
                val s = SessionInfo.parse(m); session = s
                pen.sessionId = s.id; finger.sessionId = s.id
                withContext(Dispatchers.IO) { input.connect(host, s.inputTcp, s.inputToken) }
                scope.launch(Dispatchers.IO) { try { for (bytes in inputQueue) input.send(bytes) } catch (e: Exception) { fail(e) } }
                acquireWifiLock()
                // A dedicated display-priority thread rather than the shared IO pool: every frame passes
                // through it on the way to the decoder. It ends when close() closes the socket.
                val receiver = video!!
                kotlin.concurrent.thread(name = "MacTab-video-rx") {
                    Process.setThreadPriority(Process.THREAD_PRIORITY_DISPLAY)
                    try { receiver.receive(address, { packet, now ->
                        val a = assembler
                        if (packet.sessionId == s.id) { countPacket(packet.packetSeq); a?.accept(packet, now) }
                    }, { now -> assembler?.let { it.poll(now); it.assembling() } ?: false }) } catch (e: Exception) { fail(e) }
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
                active = true; gate.activate(c.id); syncInput(); syncOrientation()
                if (c.hasVideo) requestKeyframe("initial_idr")
            }
            "heartbeat" -> lastHeartbeatUs = UptimeClock.nowUs()
            "bye" -> when (val reason = m.optString("reason")) {
                "reconnect" -> { close(); listener.reconnect("맥 설정이 바뀌어 다시 연결하는 중…") }
                "timeout" -> { close(); listener.reconnect("맥에 태블릿 신호가 닿지 않아 다시 연결하는 중…") }
                else -> fail(IllegalStateException(byeMessage(reason)))
            }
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
        finger.cancel(); finger.enabled = false
        pen.pause(); gate.prepare(c.id, c.hasVideo)
        scope.launch {
            try {
                assembler = null; decoder?.stopAndWait(); decoder = null
                config = c; pen.configId = c.id; finger.configId = c.id
                val surface = listener.prepare(c)
                if (c.hasVideo) {
                    val d = VideoDecoder(c, surface, {
                        scope.launch { if (config?.id == c.id) { gate.rendered(c.id); syncInput() } }
                    }, { reason -> assembler?.recover(reason) }, ::fail)
                    d.clockOffsetUs = offsetUs
                    decoder = d
                    d.start()
                    assembler = FrameAssembler(session!!.id, c.id, {
                        receivedFrames++
                        offsetUs?.let { off -> arrivalLatency.add(it.readyUs + off - it.captureTimeUs) }
                        d.submit(it)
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
        finger.enabled = gate.enabled && fingerAllowed
        if (pen.enabled && !wasEnabled) listener.status(if (config?.hasVideo == true) "화면 연결됨" else "펜 타블렛 · 맥 화면을 보며 그리세요")
    }
    private val inputBatch = java.io.ByteArrayOutputStream(1024)
    private var batching = false
    /**
     * UI thread. The input messages [block] produces (one MotionEvent: samples, state changes) leave as
     * one TCP write instead of one channel hop and write each. Same bytes in the same order on the wire.
     */
    fun batchInput(block: () -> Unit) {
        if (batching) { block(); return }
        batching = true; inputBatch.reset()
        try { block() } finally {
            batching = false
            if (inputBatch.size() > 0) queueInput(inputBatch.toByteArray())
        }
    }
    private fun sendInput(bytes: ByteArray) {
        if (batching) inputBatch.write(bytes) else queueInput(bytes)
    }
    private fun queueInput(bytes: ByteArray) {
        if (!closed && inputQueue.trySend(bytes).isFailure) fail(IllegalStateException("입력 전송이 밀려 연결을 종료했습니다"))
    }
    private fun sendControl(m: JSONObject) {
        if (!closed && controlQueue.trySend(m).isFailure) fail(IllegalStateException("제어 전송 대기열이 가득 찼습니다"))
    }
    /** Any thread (the assembler calls it from the receive thread). */
    private fun requestKeyframe(reason: String) {
        if (reason != "waiting_idr") Log.i("MacTab", "video recovery: $reason ${assembler?.lastMiss ?: ""}")
        val c = config ?: return
        if (!c.hasVideo || closed) return
        when (val delayUs = keyThrottle.request(UptimeClock.nowUs())) {
            KeyframeThrottle.SEND_NOW -> sendKeyframeRequest(c.id, reason)
            KeyframeThrottle.ALREADY_PLANNED -> Unit
            // Inside the rate limit: send once when it ends if the IDR is still missing, instead of
            // leaving the screen frozen until the next 1 s heartbeat retry.
            else -> scope.launch {
                delay((delayUs + 999) / 1000)
                val now = config
                val still = !closed && active && now?.hasVideo == true && assembler?.waitingForIdr == true
                if (keyThrottle.fire(UptimeClock.nowUs(), still) && now != null) sendKeyframeRequest(now.id, "$reason (deferred)")
            }
        }
    }
    private fun sendKeyframeRequest(configId: Int, reason: String) {
        sendControl(JSONObject().put("type", "keyframeRequest").put("configId", configId)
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
            // Wi-Fi can stall for a few seconds; the Mac waits as long before giving up (protocol 6.3).
            if (now - lastHeartbeatUs > 10_000_000) {
                Log.w("MacTab", "no heartbeat from the Mac for 10 s, reconnecting")
                close(); listener.reconnect("맥의 응답이 없어 다시 연결하는 중…"); break
            }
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
            val arrival = arrivalLatency.take()
            arrival?.let { stats.put("arrivalP50Us", it.p50).put("arrivalP95Us", it.p95).put("arrivalMaxUs", it.max) }
            val decode = d?.decodeLatency?.take()
            decode?.let { stats.put("decodeP50Us", it.p50).put("decodeP95Us", it.p95) }
            if (d != null) perf(d, stats, decode, arrival)
            // Debug frame timing: off the video path (the decoder only stores rows), formatted here.
            if (d != null) { if (FrameRecorder.enabled) d.frames.drain(offsetUs, uncertaintyUs) { Log.i("MacTabFrames", it) } else d.frames.skip() }
            sendControl(stats)
            alignSwitched = AlignControl.tick() // after the window was read, so a window has one mode
            val c = config
            val currentMa = batteryCurrentMa()
            if (debuggable) Log.i("MacTab", "power: battery ${currentMa ?: "?"} mA, display ${stats.getDouble("displayFps")} fps")
            if (gate.enabled && c?.hasVideo == true) listener.info(com.androidmac.client.ui.LinkInfo(
                stream = "${c.codec.uppercase()} ${c.width}×${c.height} · ${c.fps}fps 요청",
                receiveFps = stats.getDouble("receiveFps"), displayFps = stats.getDouble("displayFps"), panelHz = listener.panelRate(),
                rttMs = lastRttUs?.let { it / 1000.0 }, arrivalP50Ms = arrival?.let { it.p50 / 1000.0 },
                arrivalP95Ms = arrival?.let { it.p95 / 1000.0 }, decodeP50Ms = decode?.let { it.p50 / 1000.0 },
                lostPackets = lostPackets, lateFrames = assembler?.lostFrames ?: 0L,
                thermal = stats.getInt("thermalStatus"), batteryMa = currentMa))
            prevRx = receivedFrames; prevDecoded = decoded; prevRendered = rendered; previousUs = now
            if (active && assembler?.waitingForIdr == true) requestKeyframe("waiting_idr")
        }
    }
    private var prevStutters = 0L
    private var perfDecoder: VideoDecoder? = null
    private val prevBands = LongArray(PERF_COUNTERS)
    /**
     * Splits the tablet end of the pipeline into stages: input wait (queued → codec input buffer), codec
     * (input → output), render (output → estimated present), display interval, and capture → estimated
     * present. "~" marks Choreographer estimates, not measured present times (see VideoDecoder.rendered).
     * Optional `stats` fields (protocol: additions only) and one `perf` log line a second.
     */
    private fun perf(d: VideoDecoder, stats: JSONObject, decode: LatencyWindow.Summary?, arrival: LatencyWindow.Summary?) {
        val wait = d.inputWait.take(); val codec = d.codecLatency.take(); val render = d.renderLatency.take()
        val interval = d.displayInterval.take(); val shown = d.captureToDisplay.take()
        val callback = d.renderCallback.take()
        if (d !== perfDecoder) { perfDecoder = d; prevStutters = 0; prevBands.fill(0); prevDecodedForPerf = 0 } // a new decoder counts from zero
        val frames = d.decodedFrames - prevDecodedForPerf; prevDecodedForPerf = d.decodedFrames
        val stutters = d.stutters; val newStutters = stutters - prevStutters; prevStutters = stutters
        // Counters since the previous second: callback overlaps, predicted overlaps, four interval bands,
        // then one per alignment branch (PresentAligner.BRANCH_NAMES).
        val b = d.alignBranches; val p = d.paceOutcomes
        val now = LongArray(PERF_COUNTERS) {
            when (it) {
                0 -> d.overlappedFrames; 1 -> d.predictedOverlaps
                2 -> d.interval8; 3 -> d.interval16; 4 -> d.interval33; 5 -> d.intervalLonger
                in 6 until 6 + PresentAligner.BRANCHES -> b.get(it - 6)
                else -> p.get(it - 6 - PresentAligner.BRANCHES)
            }
        }
        val delta = LongArray(now.size) { now[it] - prevBands[it] }; now.copyInto(prevBands)
        val shownIntervals = maxOf(1L, delta[2] + delta[3] + delta[4] + delta[5])
        fun pct(i: Int) = delta[i] * 100 / shownIntervals
        // The mode the whole window ran under; "switched" marks the first window after a change, which
        // still holds frames decided under the previous mode.
        val policy = AlignControl.current; val mode = policy.label
        stats.put("overlappedFrames", delta[0]).put("predictedOverlaps", delta[1])
            .put("interval8Pct", pct(2)).put("interval16Pct", pct(3)).put("interval33Pct", pct(4)).put("intervalLongerPct", pct(5))
            .put("alignMode", policy.align).put("paceLatencyUs", policy.paceLatencyUs).put("alignCycling", AlignControl.cycling).put("alignSwitched", alignSwitched)
        val branchText = StringBuilder()
        for (i in PresentAligner.BRANCH_NAMES.indices) {
            val name = PresentAligner.BRANCH_NAMES[i]
            stats.put("align" + name.replaceFirstChar { it.uppercase() }, delta[6 + i])
            branchText.append(if (i == 0) "" else "/").append(delta[6 + i])
        }
        val paceText = StringBuilder()
        for (i in PacedPresenter.OUTCOME_NAMES.indices) {
            val v = delta[6 + PresentAligner.BRANCHES + i]
            stats.put("pace" + PacedPresenter.OUTCOME_NAMES[i].replaceFirstChar { it.uppercase() }, v)
            paceText.append(if (i == 0) "" else "/").append(v)
        }
        wait?.let { stats.put("inputWaitP50Us", it.p50).put("inputWaitP95Us", it.p95) }
        codec?.let { stats.put("codecP50Us", it.p50).put("codecP95Us", it.p95).put("codecMaxUs", it.max) }
        render?.let { stats.put("renderP50Us", it.p50).put("renderP95Us", it.p95) }
        callback?.let { stats.put("renderCallbackP50Us", it.p50).put("renderCallbackP95Us", it.p95) }
        interval?.let { stats.put("displayIntervalP50Us", it.p50).put("displayIntervalP95Us", it.p95).put("displayIntervalMaxUs", it.max) }
        stats.put("displayStutters", newStutters)
        shown?.let { stats.put("captureToDisplayP50Us", it.p50).put("captureToDisplayP95Us", it.p95) }
        if (d.lowLatencySet.isNotEmpty()) stats.put("decoderLowLatencySet", d.lowLatencySet)
        if (decode == null && interval == null) return // still screen: nothing to report
        fun ms(s: LatencyWindow.Summary?) = s?.let { "%.1f/%.1f".format(it.p50 / 1000.0, it.p95 / 1000.0) } ?: "-"
        Log.i("MacTab", "perf align $mode cycle ${if (AlignControl.cycling) "on" else "off"}${if (alignSwitched) " switched" else ""} " +
            "p50/p95 ms: arrival ${ms(arrival)} wait ${ms(wait)} codec ${ms(codec)} " +
            "render~ ${ms(render)} cb ${ms(callback)} capture→shown~ ${ms(shown)} interval~ ${ms(interval)} max ${interval?.let { "%.1f".format(it.max / 1000.0) } ?: "-"} " +
            "stutters $newStutters overlapped ${delta[0]} predicted ${delta[1]} " +
            "branches off/natural/deferred/replaced/noVsync/noTimeline $branchText " +
            "pace onTime/late/pacedDrop/noVsync $paceText " +
            "bands 8/16/33/longer ${pct(2)}/${pct(3)}/${pct(4)}/${pct(5)}% " +
            "frames $frames set ${d.lowLatencySet}")
    }
    private var alignSwitched = false
    private var prevDecodedForPerf = 0L
    private companion object { const val PERF_COUNTERS = 6 + PresentAligner.BRANCHES + PacedPresenter.OUTCOMES }
    private suspend fun startClock(address: InetAddress, s: SessionInfo) {
        // connect() on a DatagramSocket is network I/O; on the main thread StrictMode throws.
        val socket = withContext(Dispatchers.IO) { DatagramSocket().apply {
            runCatching { trafficClass = com.androidmac.client.touch.TouchSender.TOS_INTERACTIVE }; connect(address, s.inputUdp) } }; ping = socket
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
                                lastRttUs = rtt
                                clockSamples.add(Triple(t4, rtt, ((t2 - t1) + (t3 - t4)) / 2))
                                while (clockSamples.isNotEmpty() && t4 - clockSamples.first().first > 30_000_000) clockSamples.removeFirst()
                                val best = clockSamples.minBy { it.second }; offsetUs = best.third; uncertaintyUs = best.second / 2
                                decoder?.clockOffsetUs = best.third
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
    private val battery = context.getSystemService(android.os.BatteryManager::class.java)
    private val debuggable = context.applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE != 0
    /** Battery current, negative while discharging. Some devices report mA instead of the documented µA. */
    private fun batteryCurrentMa(): Int? {
        val v = battery?.getIntProperty(android.os.BatteryManager.BATTERY_PROPERTY_CURRENT_NOW) ?: return null
        if (v == Int.MIN_VALUE || v == 0) return null
        return if (kotlin.math.abs(v) > 20_000) v / 1000 else v
    }
    private fun byeMessage(reason: String) = when (reason) {
        "disconnected on the Mac" -> "맥에서 연결 끊기를 눌렀습니다"
        "shutdown" -> "맥의 MacTab이 종료됐습니다"
        "replaced" -> "다른 연결이 이 연결을 대신했습니다"
        else -> "맥과의 연결이 끊겼습니다"
    }
    private fun fail(t: Throwable) {
        if (t is CancellationException || closed) return
        Log.w("MacTab", "session failed", t)
        scope.launch { if (!closed) { listener.failed(t.message ?: "연결 오류"); close() } }
    }
    fun close() {
        if (closed) return
        // The normal exit gives the FIFO reset a bounded chance to reach the peer. Closing control
        // is the final release mechanism if the input socket is blocked.
        finger.cancel(); finger.enabled = false
        pen.reset(); gate.close(); closed = true
        keyThrottle.cancel()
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
