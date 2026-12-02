package com.androidmac.client.inputshare

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Binder
import android.os.Build
import android.os.IBinder
import android.util.Log
import com.androidmac.client.BuildConfig
import com.androidmac.client.control.ControlClient
import com.androidmac.client.security.TrustedMacs
import com.androidmac.client.security.Identity
import org.json.JSONObject
import rikka.shizuku.Shizuku
import java.io.BufferedReader
import java.io.BufferedWriter
import java.io.InputStreamReader
import java.io.OutputStreamWriter
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket

/**
 * Persistent ForegroundService hosting the direct TLS 1.3 input-share endpoint for Mac.
 * Authentication reuses MacTab's existing Identity certificate (pinned by fingerprint) + a 256-bit
 * token exchanged over the already-authenticated MacTab control channel.
 * Privileged input (/dev/uhid, Samsung cursor coordinates, SurfaceControl) is delegated to
 * [InputWorkerService] over Shizuku Binder.
 */
class InputShareService : Service() {
    data class DirectEndpoint(
        val port: Int,
        val fingerprint: String,
        val token: String,
        val ready: Boolean,
        val status: String
    )

    companion object {
        private const val TAG = "MacTabDirectInput"
        private const val CHANNEL_ID = "mactab_direct_inputshare"
        private const val NOTIF_ID = 4301
        private const val PREFERRED_PORT = 19444
        private const val SERVICE_TYPE = "_mactab-tab-input._tcp."
        private const val TOKEN_TTL_NS = 30_000_000_000L // 30s single-use token

        const val ACTION_START = "com.androidmac.client.inputshare.START"
        const val ACTION_STOP = "com.androidmac.client.inputshare.STOP"

        @Volatile var isRunning = false
            private set
        @Volatile var listenPort = 0
            private set
        @Volatile var workerReady = false
            private set
        @Volatile var directConnected = false
            private set
        @Volatile var statusText = "중지됨"
            private set
        @Volatile var onStateChanged: (() -> Unit)? = null

        private val tokenLock = Any()
        private var pendingToken: String? = null
        private var pendingTokenExpiresNs: Long = 0L

        fun isShizukuAvailable(): Boolean = runCatching { Shizuku.pingBinder() }.getOrDefault(false)

        fun hasShizukuPermission(): Boolean =
            isShizukuAvailable() && runCatching { Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED }.getOrDefault(false)

        /** Issues a short-lived (30s) single-use in-memory token. Never persisted to disk. */
        fun issueEndpoint(forRecovery: Boolean = false): DirectEndpoint? {
            if (!isRunning || !workerReady || listenPort <= 0) return null
            val raw = ByteArray(32).also { SecureRandom().nextBytes(it) }
            val hex = raw.joinToString("") { "%02x".format(it) }
            synchronized(tokenLock) {
                // Give a foreground handoff or a previous offer time to complete.
                if (forRecovery && pendingToken != null &&
                    pendingTokenExpiresNs - System.nanoTime() > TOKEN_TTL_NS - 7_000_000_000L) return null
                pendingToken = hex
                pendingTokenExpiresNs = System.nanoTime() + TOKEN_TTL_NS
            }
            return DirectEndpoint(
                port = listenPort,
                fingerprint = Identity.fingerprint,
                token = hex,
                ready = workerReady,
                status = statusText
            )
        }

        private fun consumeToken(candidate: String): Boolean {
            if (candidate.length != 64) return false
            synchronized(tokenLock) {
                val expected = pendingToken ?: return false
                if (System.nanoTime() > pendingTokenExpiresNs) {
                    pendingToken = null
                    pendingTokenExpiresNs = 0L
                    return false
                }
                val ok = MessageDigest.isEqual(
                    expected.toByteArray(StandardCharsets.US_ASCII),
                    candidate.toByteArray(StandardCharsets.US_ASCII)
                )
                if (ok) {
                    pendingToken = null
                    pendingTokenExpiresNs = 0L
                }
                return ok
            }
        }

        private fun clearPendingToken() {
            synchronized(tokenLock) {
                pendingToken = null
                pendingTokenExpiresNs = 0L
            }
        }

        fun start(context: Context) {
            val intent = Intent(context, InputShareService::class.java).setAction(ACTION_START)
            context.startForegroundService(intent)
        }

        fun rememberRecoveryHost(context: Context, host: String, port: Int, fingerprint: String) {
            val prefs = context.getSharedPreferences("input_share_recovery", Context.MODE_PRIVATE)
            if (prefs.getString("host", null) == host && prefs.getInt("port", 0) == port &&
                prefs.getString("fingerprint", null) == fingerprint) return
            prefs.edit().putString("host", host).putInt("port", port).putString("fingerprint", fingerprint).apply()
        }

        fun stop(context: Context) {
            context.getSharedPreferences("input_share_recovery", Context.MODE_PRIVATE).edit().clear().apply()
            if (!isRunning) return
            val intent = Intent(context, InputShareService::class.java).setAction(ACTION_STOP)
            context.startService(intent)
        }
    }

    private var explicitlyStopped = false
    private val clientToken = Binder()
    private val acceptExec = Executors.newSingleThreadExecutor { r -> Thread(r, "mactab-direct-accept").apply { isDaemon = true } }
    private val clientExec = Executors.newSingleThreadExecutor { r -> Thread(r, "mactab-direct-client").apply { isDaemon = true } }
    private val ioExec = Executors.newSingleThreadExecutor { r -> Thread(r, "mactab-direct-worker").apply { isDaemon = true } }
    private val stopped = AtomicBoolean(false)
    private val recoveryExec = Executors.newSingleThreadScheduledExecutor()
    private var recoveryTask: java.util.concurrent.ScheduledFuture<*>? = null
    @Volatile private var recoveryClient: ControlClient? = null
    private var recoveryFailStreak = 0

    @Volatile private var worker: IInputWorker? = null
    @Volatile private var serverSocket: SSLServerSocket? = null
    @Volatile private var activeSocket: SSLSocket? = null
    @Volatile private var outgoingQueue: ArrayBlockingQueue<String>? = null
    @Volatile private var rebindAttempted = false

    private val nsdLock = Any()
    private var nsdManager: NsdManager? = null
    private var nsdListener: NsdManager.RegistrationListener? = null
    private var netCallback: ConnectivityManager.NetworkCallback? = null

    // Reused buffers for single client-reader thread dispatchMessage
    private val tpIds = IntArray(5)
    private val tpTips = BooleanArray(5)
    private val tpXs = IntArray(5)
    private val tpYs = IntArray(5)
    private val kbReport = ByteArray(8)

    private val userServiceArgs by lazy {
        Shizuku.UserServiceArgs(ComponentName(packageName, InputWorkerService::class.java.name))
            .daemon(true)
            .processNameSuffix("inputworker")
            .debuggable(BuildConfig.DEBUG)
            .version(BuildConfig.VERSION_CODE * 100 + InputWorkerService.WORKER_VERSION)
    }

    private val workerCallback = object : IInputWorkerCallback.Stub() {
        override fun onEventJson(jsonLine: String?) {
            if (jsonLine.isNullOrEmpty()) return
            outgoingQueue?.offer(jsonLine)
        }
    }

    private val serviceConnection = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, service: IBinder?) {
            val w = IInputWorker.Stub.asInterface(service)
            ioExec.execute {
                try {
                    val regRaw = w.registerClient(clientToken, workerCallback)
                    val reg = JSONObject(regRaw)
                    val ver = reg.optInt("workerVersion", -1)
                    if (ver != InputWorkerService.WORKER_VERSION) {
                        if (!rebindAttempted) {
                            rebindAttempted = true
                            Log.w(TAG, "Stale UserService version=$ver (expected ${InputWorkerService.WORKER_VERSION}); recreating")
                            runCatching { Shizuku.unbindUserService(userServiceArgs, this, true) }
                            Thread.sleep(250)
                            if (!stopped.get()) bindShizukuWorker()
                        } else {
                            worker = null
                            workerReady = false
                            updateStatus("Shizuku 워커 버전 불일치 ($ver)")
                        }
                        return@execute
                    }
                    rebindAttempted = false
                    worker = w
                    val init = JSONObject(w.initDevices())
                    workerReady = init.optBoolean("ok")
                    Log.i(TAG, "Worker bound: reg=$regRaw init=$init")
                    updateStatus(if (workerReady) "직접 TLS (Shizuku) 준비됨" else "입력 장치 초기화 실패: $init")
                } catch (t: Throwable) {
                    Log.e(TAG, "Worker setup failed", t)
                    worker = null
                    workerReady = false
                    updateStatus("Shizuku 워커 연결 오류: ${t.message}")
                }
            }
        }

        override fun onServiceDisconnected(name: ComponentName?) {
            worker = null
            workerReady = false
            runCatching { activeSocket?.close() }
            updateStatus("Shizuku 워커 연결 끊김 · 재연결 대기")
        }
    }

    private val binderDeadListener = Shizuku.OnBinderDeadListener {
        worker = null
        workerReady = false
        runCatching { activeSocket?.close() }
        updateStatus("Shizuku 중지됨 · 재시작 대기")
    }

    private val binderReceivedListener = Shizuku.OnBinderReceivedListener {
        if (!stopped.get() && worker == null && hasShizukuPermission()) {
            bindShizukuWorker()
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            explicitlyStopped = true
            stopSelf()
            return START_NOT_STICKY
        }
        if (isRunning) {
            if (worker == null && hasShizukuPermission()) bindShizukuWorker()
            return START_STICKY
        }
        startForegroundCompat()
        stopped.set(false)
        isRunning = true
        Shizuku.addBinderDeadListener(binderDeadListener)
        Shizuku.addBinderReceivedListenerSticky(binderReceivedListener)
        bindShizukuWorker()
        startTlsServer()
        scheduleRecovery(2)
        registerNetworkWatcher()
        return START_STICKY
    }

    override fun onDestroy() {
        stopped.set(true)
        synchronized(this) { recoveryTask?.cancel(false); recoveryExec.shutdownNow() }
        recoveryClient?.close()
        directConnected = false
        isRunning = false
        workerReady = false
        listenPort = 0
        clearPendingToken()
        Shizuku.removeBinderDeadListener(binderDeadListener)
        Shizuku.removeBinderReceivedListener(binderReceivedListener)
        unregisterNetworkWatcher()
        unregisterNsd()
        runCatching { activeSocket?.close() }
        runCatching { serverSocket?.close() }
        runCatching { worker?.releaseAll() }
        runCatching { worker?.registerClient(null, null) }
        worker = null
        runCatching { Shizuku.unbindUserService(userServiceArgs, serviceConnection, explicitlyStopped) }
        acceptExec.shutdownNow()
        clientExec.shutdownNow()
        ioExec.shutdownNow()
        updateStatus("중지됨")
        super.onDestroy()
    }

    private fun startForegroundCompat() {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_ID) == null) {
            nm.createNotificationChannel(
                NotificationChannel(CHANNEL_ID, "MacTab 직접 입력 공유", NotificationManager.IMPORTANCE_LOW)
            )
        }
        val notif = directNotification()
        if (Build.VERSION.SDK_INT >= 29) {
            startForeground(NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIF_ID, notif)
        }
    }

    private fun directNotification(): Notification = Notification.Builder(this, CHANNEL_ID)
            .setContentTitle("MacTab 입력 공유 (직접 TLS)")
            .setContentText(if (directConnected) "Mac과 직접 연결됨" else "Mac의 직접 연결 대기 중")
            .setSmallIcon(android.R.drawable.stat_sys_data_bluetooth)
            .setOngoing(true)
            .build()

    private fun setDirectConnected(value: Boolean) {
        directConnected = value
        if (value) recoveryFailStreak = 0
        if (!stopped.get()) runCatching {
            getSystemService(NotificationManager::class.java).notify(NOTIF_ID, directNotification())
        }
        if (!value) scheduleRecovery(1)
        onStateChanged?.invoke()
    }

    @Synchronized private fun scheduleRecovery(delaySeconds: Long) {
        if (stopped.get() || directConnected) return
        recoveryTask?.cancel(false)
        recoveryTask = recoveryExec.schedule({
            if (directConnected || stopped.get()) return@schedule
            val next = try {
                if (workerReady) offerRecovery() else {
                    refreshWorker()
                    6L
                }
            } catch (_: Exception) {
                12L
            }
            scheduleRecovery(next)
        }, delaySeconds, TimeUnit.SECONDS)
    }

    private fun refreshWorker() {
        if (!hasShizukuPermission() || stopped.get()) return
        val current = worker
        if (current == null) {
            bindShizukuWorker()
        } else if (JSONObject(current.initDevices()).optBoolean("ok") && current === worker) {
            workerReady = true
            updateStatus("직접 TLS (Shizuku) 준비됨")
        }
    }

    // This one-shot request never takes ownership of the Mac's foreground control session.
    private fun offerRecovery(): Long {
        val prefs = getSharedPreferences("input_share_recovery", Context.MODE_PRIVATE)
        val host = prefs.getString("host", null) ?: return 5
        val fp = prefs.getString("fingerprint", null) ?: return 5
        if (!TrustedMacs(this).contains(fp)) return 15
        synchronized(tokenLock) {
            if (pendingToken != null && pendingTokenExpiresNs - System.nanoTime() >
                TOKEN_TTL_NS - 7_000_000_000L) return 2
        }
        val client = ControlClient()
        recoveryClient = client
        try {
            if (stopped.get()) return 15
            client.connect(host, prefs.getInt("port", 9000), readTimeoutMs = 4000)
            if (client.macFingerprint != fp || directConnected || stopped.get() ||
                prefs.getString("fingerprint", null) != fp || !TrustedMacs(this).contains(fp)) return 15
            val ep = issueEndpoint(forRecovery = true) ?: return 2
            client.send(JSONObject().put("type", "inputShareRecovery").put("proto", 2)
                .put("device", Build.MODEL).put("inputShareDirect", JSONObject()
                    .put("port", ep.port).put("fingerprint", ep.fingerprint).put("token", ep.token)))
            val st = client.read().optString("state")
            if (st == "offered") {
                recoveryFailStreak = 0
                return 4
            }
            recoveryFailStreak = minOf(4, recoveryFailStreak + 1)
            return minOf(30L, 5L shl (recoveryFailStreak - 1))
        } catch (e: Exception) {
            recoveryFailStreak = minOf(4, recoveryFailStreak + 1)
            throw e
        } finally {
            client.close()
            recoveryClient = null
        }
    }

    private fun bindShizukuWorker() {
        if (!hasShizukuPermission()) {
            updateStatus("Shizuku 권한 필요")
            return
        }
        runCatching { Shizuku.bindUserService(userServiceArgs, serviceConnection) }
            .onFailure { updateStatus("Shizuku 바인딩 실패: ${it.message}") }
    }

    private fun startTlsServer() {
        acceptExec.execute {
            try {
                val srv = runCatching { Identity.createServerSocket(PREFERRED_PORT) }
                    .getOrElse { Identity.createServerSocket(0) }
                serverSocket = srv
                listenPort = srv.localPort
                registerNsd(listenPort)
                Log.i(TAG, "Direct TLS 1.3 input server listening on :$listenPort (fp=${Identity.fingerprint.take(16)}…)")
                updateStatus(if (workerReady) "직접 TLS (Shizuku) 준비됨" else "직접 TLS 서버 대기 중 (:$listenPort)")

                while (!stopped.get() && !srv.isClosed) {
                    val sock = try {
                        srv.accept() as SSLSocket
                    } catch (e: Exception) {
                        if (stopped.get()) break
                        Log.w(TAG, "accept error: $e")
                        continue
                    }
                    runCatching { activeSocket?.close() }
                    activeSocket = sock
                    clientExec.execute { handleClient(sock) }
                }
            } catch (t: Throwable) {
                Log.e(TAG, "TLS server error", t)
                updateStatus("직접 TLS 서버 오류: ${t.message}")
            }
        }
    }

    private fun enqueueControl(queue: ArrayBlockingQueue<String>, line: String) {
        if (!queue.offer(line)) {
            queue.poll()
            queue.offer(line)
        }
    }

    private fun handleClient(sock: SSLSocket) {
        val queue = ArrayBlockingQueue<String>(128)
        outgoingQueue = queue
        var writerThread: Thread? = null
        try {
            sock.tcpNoDelay = true
            sock.soTimeout = 3500
            sock.startHandshake()

            val reader = BufferedReader(InputStreamReader(sock.inputStream, StandardCharsets.UTF_8))
            val helloLine = reader.readLine() ?: return
            val hello = JSONObject(helloLine)
            val tok = hello.optString("token")
            if (hello.optString("type") != "hello" ||
                hello.optInt("protocol") != 1 ||
                !consumeToken(tok)
            ) {
                Log.w(TAG, "Rejected unauthenticated/expired client from ${sock.remoteSocketAddress}")
                return
            }

            val writerOpen = AtomicBoolean(true)
            writerThread = Thread({
                try {
                    val out = BufferedWriter(OutputStreamWriter(sock.outputStream, StandardCharsets.UTF_8))
                    while (writerOpen.get() && !sock.isClosed) {
                        var line = queue.take()
                        while (true) {
                            if (line == "__EOF__") {
                                out.flush()
                                return@Thread
                            }
                            out.write(line)
                            out.newLine()
                            line = queue.poll() ?: break
                        }
                        out.flush()
                    }
                } catch (_: Exception) {
                    runCatching { sock.close() }
                }
            }, "mactab-direct-writer").apply { isDaemon = true; start() }

            // Wait briefly if worker binding is still finishing
            var w = worker
            var waited = 0
            while (w == null && waited < 3000 && !stopped.get()) {
                Thread.sleep(50)
                waited += 50
                w = worker
            }
            if (w == null) {
                enqueueControl(queue, JSONObject().put("type", "rejected").put("reason", "shizuku_unavailable").toString())
                Thread.sleep(30)
                return
            }
            if (!JSONObject(w.initDevices()).optBoolean("ok")) return
            val probe = JSONObject(w.probe())
            enqueueControl(
                queue,
                probe
                    .put("type", "hello")
                    .put("protocol", 1)
                    .put("deviceName", Build.MODEL)
                    .toString()
            )
            setDirectConnected(true)
            Log.i(TAG, "Direct TLS client authenticated from ${sock.remoteSocketAddress}")

            while (!stopped.get() && !sock.isClosed) {
                val line = reader.readLine() ?: break
                if (line.length > 4096) break
                val m = JSONObject(line)
                if (!dispatchMessage(w, m, queue)) break
            }
        } catch (e: Exception) {
            Log.i(TAG, "Direct TLS client disconnected: ${e.javaClass.simpleName}: ${e.message}")
        } finally {
            if (directConnected) {
                setDirectConnected(false)
                runCatching { worker?.releaseAll() }
            }
            queue.offer("__EOF__")
            runCatching { sock.close() }
            writerThread?.interrupt()
            if (outgoingQueue === queue) outgoingQueue = null
            if (activeSocket === sock) activeSocket = null
        }
    }

    private fun dispatchMessage(w: IInputWorker, m: JSONObject, queue: ArrayBlockingQueue<String>): Boolean {
        when (m.optString("type")) {
            "ping" -> {
                val received = System.nanoTime()
                enqueueControl(
                    queue,
                    JSONObject()
                        .put("type", "pong")
                        .put("id", m.optLong("id"))
                        .put("receivedNs", received)
                        .put("sentNs", System.nanoTime())
                        .toString()
                )
                w.heartbeat(m.optLong("epoch", 0L))
            }
            "stop" -> {
                w.releaseAll()
                return false
            }
            "leave" -> {
                val resp = w.leaveSession(m.optLong("epoch"), m.optBoolean("keepOverlay", false))
                enqueueControl(queue, resp)
            }
            "enter" -> {
                val resp = w.enterSession(
                    m.getLong("epoch"),
                    m.getDouble("x").toFloat(),
                    m.getDouble("y").toFloat(),
                    m.optString("edge", ""),
                    m.optDouble("position", 0.5).toFloat(),
                    m.optDouble("tilt", 0.0).toFloat()
                )
                enqueueControl(queue, resp)
            }
            "pointer" -> {
                w.sendMouse(
                    m.getLong("epoch"),
                    m.getLong("seq"),
                    m.getInt("buttons"),
                    m.getInt("dx"),
                    m.getInt("dy"),
                    m.optBoolean("ack", false)
                )
            }
            "keyboard" -> {
                val arr = m.getJSONArray("report")
                if (arr.length() == 8) {
                    for (i in 0 until 8) kbReport[i] = arr.getInt(i).toByte()
                    w.sendKeyboard(m.getLong("epoch"), m.getLong("seq"), kbReport, m.optBoolean("ack", false))
                }
            }
            "touchpad" -> {
                val contacts = m.getJSONArray("c")
                val n = minOf(5, contacts.length())
                for (i in 0 until n) {
                    val item = contacts.getJSONArray(i)
                    tpIds[i] = item.getInt(0)
                    tpTips[i] = item.getInt(1) != 0
                    tpXs[i] = item.getInt(2)
                    tpYs[i] = item.getInt(3)
                }
                w.sendTouchpad(
                    m.getLong("epoch"),
                    m.getLong("seq"),
                    tpIds, tpTips, tpXs, tpYs, n,
                    m.optInt("t", 0),
                    m.optInt("b", 0) != 0,
                    m.optBoolean("ack", false)
                )
            }
            "scroll" -> {
                w.sendScroll(
                    m.getLong("epoch"),
                    m.getLong("seq"),
                    m.getDouble("x").toFloat(),
                    m.getDouble("y").toFloat(),
                    m.optBoolean("ack", false)
                )
            }
            "transition" -> {
                w.sendTransition(
                    m.optString("phase", ""),
                    m.optString("edge", ""),
                    m.optDouble("position", 0.5).toFloat(),
                    m.optDouble("progress", 0.0).toFloat(),
                    m.optDouble("tilt", 0.0).toFloat()
                )
            }
        }
        return true
    }

    private fun registerNsd(port: Int) {
        synchronized(nsdLock) {
            unregisterNsdLocked()
            if (stopped.get()) return
            try {
                val mgr = getSystemService(Context.NSD_SERVICE) as NsdManager
                nsdManager = mgr
                val info = NsdServiceInfo().apply {
                    serviceName = "MacTab-${Build.MODEL}"
                    serviceType = SERVICE_TYPE
                    setPort(port)
                    setAttribute("fp", Identity.fingerprint.take(16))
                    setAttribute("model", Build.MODEL)
                }
                val listener = object : NsdManager.RegistrationListener {
                    override fun onServiceRegistered(serviceInfo: NsdServiceInfo) {
                        Log.i(TAG, "NSD registered: ${serviceInfo.serviceName} port=$port")
                    }
                    override fun onRegistrationFailed(serviceInfo: NsdServiceInfo, errorCode: Int) {
                        Log.w(TAG, "NSD register failed: $errorCode")
                    }
                    override fun onServiceUnregistered(serviceInfo: NsdServiceInfo) {}
                    override fun onUnregistrationFailed(serviceInfo: NsdServiceInfo, errorCode: Int) {}
                }
                nsdListener = listener
                mgr.registerService(info, NsdManager.PROTOCOL_DNS_SD, listener)
            } catch (t: Throwable) {
                Log.w(TAG, "NSD error: $t")
            }
        }
    }

    private fun unregisterNsd() {
        synchronized(nsdLock) { unregisterNsdLocked() }
    }

    private fun unregisterNsdLocked() {
        val mgr = nsdManager ?: return
        val l = nsdListener ?: return
        runCatching { mgr.unregisterService(l) }
        nsdListener = null
    }

    private fun registerNetworkWatcher() {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                if (listenPort > 0 && !stopped.get()) {
                    Log.i(TAG, "Network changed -> refreshing NSD :$listenPort")
                    registerNsd(listenPort)
                }
            }
        }
        netCallback = cb
        runCatching { cm.registerDefaultNetworkCallback(cb) }
    }

    private fun unregisterNetworkWatcher() {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
        netCallback?.let { runCatching { cm.unregisterNetworkCallback(it) } }
        netCallback = null
    }

    private fun updateStatus(text: String) {
        statusText = text
        onStateChanged?.invoke()
    }
}
