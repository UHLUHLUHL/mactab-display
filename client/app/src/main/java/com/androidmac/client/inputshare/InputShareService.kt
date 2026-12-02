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
import com.androidmac.client.security.Identity
import com.androidmac.client.security.TrustedMacs
import org.json.JSONObject
import rikka.shizuku.Shizuku
import java.security.SecureRandom
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Persistent ForegroundService managing Shizuku worker lifecycle, NSD advertisement, and
 * authenticated mTLS handoff/recovery to the Mac.
 *
 * The Direct TLS 1.3 input server itself runs inside [InputWorkerService] (uid=2000, /system/uid_0)
 * so Samsung One UI OLAF / Freecess app-cgroup freezes and background CPU throttling can never
 * stall live mouse/keyboard/touchpad traffic.
 */
class InputShareService : Service() {
    data class DirectEndpoint(
        val port: Int,
        val fingerprint: String,
        val serverFingerprint: String,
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
        private const val TOKEN_TTL_MS = 30_000L // 30s single-use token
        private const val TOKEN_TTL_NS = TOKEN_TTL_MS * 1_000_000L

        const val ACTION_START = "com.androidmac.client.inputshare.START"
        const val ACTION_STOP = "com.androidmac.client.inputshare.STOP"

        @Volatile var isRunning = false
            private set
        @Volatile var listenPort = 0
            private set
        @Volatile var workerFingerprint = ""
            private set
        @Volatile var workerReady = false
            private set
        @Volatile var directConnected = false
            private set
        @Volatile var statusText = "중지됨"
            private set
        @Volatile var onStateChanged: (() -> Unit)? = null

        @Volatile private var activeWorker: IInputWorker? = null
        private val tokenLock = Any()
        private var lastTokenExpiresNs: Long = 0L

        fun isShizukuAvailable(): Boolean = runCatching { Shizuku.pingBinder() }.getOrDefault(false)

        fun hasShizukuPermission(): Boolean =
            isShizukuAvailable() && runCatching { Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED }.getOrDefault(false)

        /** Issues a short-lived (30s) single-use in-memory token registered directly in the Shizuku worker. */
        fun issueEndpoint(forRecovery: Boolean = false): DirectEndpoint? {
            val w = activeWorker ?: return null
            val port = listenPort
            val serverFp = workerFingerprint
            if (!isRunning || !workerReady || port <= 0 || serverFp.length != 64) return null
            val raw = ByteArray(32).also { SecureRandom().nextBytes(it) }
            val hex = raw.joinToString("") { "%02x".format(it) }
            synchronized(tokenLock) {
                // Give a foreground handoff or a previous offer time to complete.
                if (forRecovery && lastTokenExpiresNs - System.nanoTime() > TOKEN_TTL_NS - 7_000_000_000L) return null
                val ok = runCatching { w.setPendingToken(hex, TOKEN_TTL_MS) }.getOrDefault(false)
                if (!ok) return null
                lastTokenExpiresNs = System.nanoTime() + TOKEN_TTL_NS
            }
            return DirectEndpoint(
                port = port,
                fingerprint = Identity.fingerprint,
                serverFingerprint = serverFp,
                token = hex,
                ready = workerReady,
                status = statusText
            )
        }

        private fun clearPendingTokenRecord() {
            synchronized(tokenLock) {
                lastTokenExpiresNs = 0L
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
    private val ioExec = Executors.newSingleThreadExecutor { r -> Thread(r, "mactab-direct-worker").apply { isDaemon = true } }
    private val stopped = AtomicBoolean(false)
    private val recoveryExec = Executors.newSingleThreadScheduledExecutor()
    private var recoveryTask: java.util.concurrent.ScheduledFuture<*>? = null
    @Volatile private var recoveryClient: ControlClient? = null
    @Volatile private var recoveryFailStreak = 0

    @Volatile private var worker: IInputWorker? = null
    @Volatile private var rebindAttempted = false

    private val nsdLock = Any()
    private var nsdManager: NsdManager? = null
    private var nsdListener: NsdManager.RegistrationListener? = null
    private var netCallback: ConnectivityManager.NetworkCallback? = null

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
            runCatching {
                val obj = JSONObject(jsonLine)
                if (obj.optString("type") == "direct_client") {
                    val connected = obj.optBoolean("connected", false)
                    val remote = obj.optString("remote", "")
                    Log.i(TAG, "Worker direct client state: connected=$connected remote=$remote")
                    setDirectConnected(connected)
                }
            }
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
                            clearWorkerState("Shizuku 워커 버전 불일치 ($ver)")
                        }
                        return@execute
                    }
                    rebindAttempted = false
                    worker = w
                    activeWorker = w
                    val init = JSONObject(w.initDevices())
                    val tls = JSONObject(w.startTlsServer(PREFERRED_PORT))
                    val port = tls.optInt("port", 0)
                    val serverFp = tls.optString("fingerprint", "")
                    val ready = init.optBoolean("ok") && tls.optBoolean("ok") && port > 0 && serverFp.length == 64
                    if (ready) {
                        listenPort = port
                        workerFingerprint = serverFp
                        workerReady = true
                        registerNsd(port)
                        if (tls.optBoolean("connected", false)) {
                            setDirectConnected(true)
                        }
                        Log.i(TAG, "Worker bound + Direct TLS ready on :$port (fp=${serverFp.take(16)}…): reg=$regRaw init=$init")
                        updateStatus("직접 TLS (Shizuku) 준비됨")
                    } else {
                        listenPort = 0
                        workerFingerprint = ""
                        workerReady = false
                        Log.w(TAG, "Worker setup incomplete: init=$init tls=$tls")
                        updateStatus("입력 장치 또는 직접 TLS 초기화 실패")
                    }
                } catch (t: Throwable) {
                    Log.e(TAG, "Worker setup failed", t)
                    clearWorkerState("Shizuku 워커 연결 오류: ${t.message}")
                }
            }
        }

        override fun onServiceDisconnected(name: ComponentName?) {
            clearWorkerState("Shizuku 워커 연결 끊김 · 재연결 대기")
            setDirectConnected(false)
        }
    }

    private fun clearWorkerState(status: String) {
        worker = null
        activeWorker = null
        workerReady = false
        listenPort = 0
        workerFingerprint = ""
        updateStatus(status)
    }

    private val binderDeadListener = Shizuku.OnBinderDeadListener {
        clearWorkerState("Shizuku 중지됨 · 재시작 대기")
        setDirectConnected(false)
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
        workerFingerprint = ""
        clearPendingTokenRecord()
        Shizuku.removeBinderDeadListener(binderDeadListener)
        Shizuku.removeBinderReceivedListener(binderReceivedListener)
        unregisterNetworkWatcher()
        unregisterNsd()
        val w = worker
        worker = null
        activeWorker = null
        runCatching { w?.stopTlsServer() }
        runCatching { w?.releaseAll() }
        runCatching { w?.registerClient(null, null) }
        runCatching { Shizuku.unbindUserService(userServiceArgs, serviceConnection, explicitlyStopped) }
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
            val next = if (workerReady && listenPort > 0 && workerFingerprint.length == 64) {
                try {
                    offerRecovery()
                } catch (_: Exception) {
                    // The Mac is asleep or unreachable (offerRecovery counted the failure): back off
                    // 5s -> 40s instead of dialing it every 12s for as long as the service lives.
                    // A network change retries at once.
                    minOf(40L, 5L shl (maxOf(1, recoveryFailStreak) - 1))
                }
            } else {
                try {
                    refreshWorker()
                    6L
                } catch (_: Exception) {
                    12L
                }
            }
            scheduleRecovery(next)
        }, delaySeconds, TimeUnit.SECONDS)
    }

    private fun refreshWorker() {
        if (!hasShizukuPermission() || stopped.get()) return
        val current = worker
        if (current == null) {
            bindShizukuWorker()
        } else {
            val initOk = JSONObject(current.initDevices()).optBoolean("ok")
            val tls = JSONObject(current.startTlsServer(PREFERRED_PORT))
            val port = tls.optInt("port", 0)
            val serverFp = tls.optString("fingerprint", "")
            if (initOk && tls.optBoolean("ok") && port > 0 && serverFp.length == 64 && current === worker) {
                listenPort = port
                workerFingerprint = serverFp
                workerReady = true
                registerNsd(port)
                updateStatus("직접 TLS (Shizuku) 준비됨")
            }
        }
    }

    // This one-shot request never takes ownership of the Mac's foreground control session.
    private fun offerRecovery(): Long {
        val prefs = getSharedPreferences("input_share_recovery", Context.MODE_PRIVATE)
        val host = prefs.getString("host", null) ?: return 5
        val fp = prefs.getString("fingerprint", null) ?: return 5
        if (!TrustedMacs(this).contains(fp)) return 15
        synchronized(tokenLock) {
            if (lastTokenExpiresNs - System.nanoTime() > TOKEN_TTL_NS - 7_000_000_000L) return 2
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
                    .put("port", ep.port)
                    .put("fingerprint", ep.fingerprint)
                    .put("serverFingerprint", ep.serverFingerprint)
                    .put("token", ep.token)))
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

    private fun registerNsd(port: Int) {
        synchronized(nsdLock) {
            unregisterNsdLocked()
            if (stopped.get() || port <= 0) return
            try {
                val mgr = getSystemService(Context.NSD_SERVICE) as NsdManager
                nsdManager = mgr
                val info = NsdServiceInfo().apply {
                    serviceName = "MacTab-${Build.MODEL}"
                    serviceType = SERVICE_TYPE
                    setPort(port)
                    setAttribute("fp", workerFingerprint.ifEmpty { Identity.fingerprint }.take(16))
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
                if (!stopped.get() && !directConnected) {
                    recoveryFailStreak = 0
                    scheduleRecovery(1)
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
