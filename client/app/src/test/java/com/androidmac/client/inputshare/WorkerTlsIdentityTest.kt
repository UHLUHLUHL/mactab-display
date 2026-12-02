package com.androidmac.client.inputshare

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.InetAddress
import java.security.cert.X509Certificate
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import javax.net.ssl.X509TrustManager

class WorkerTlsIdentityTest {
    @Test
    fun generatesValidSelfSignedCertAndCompletesTls13Handshake() {
        val id = WorkerTlsIdentity()
        assertEquals(64, id.fingerprint.length)
        assertTrue(id.fingerprint.all { it in '0'..'9' || it in 'a'..'f' })
        id.certificate.checkValidity()
        id.certificate.verify(id.certificate.publicKey)

        id.createServerSocket(0).use { srv ->
            val port = srv.localPort
            val serverDone = CountDownLatch(1)
            var serverErr: Throwable? = null
            val t = Thread {
                try {
                    (srv.accept() as SSLSocket).use { sock ->
                        sock.startHandshake()
                        sock.outputStream.write(42)
                        sock.outputStream.flush()
                    }
                } catch (e: Throwable) {
                    serverErr = e
                } finally {
                    serverDone.countDown()
                }
            }.apply { isDaemon = true; start() }

            val trustAll = object : X509TrustManager {
                override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) {}
                override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {}
                override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
            }
            val ctx = SSLContext.getInstance("TLSv1.3").apply { init(null, arrayOf(trustAll), null) }
            (ctx.socketFactory.createSocket(InetAddress.getLoopbackAddress(), port) as SSLSocket).use { cli ->
                cli.enabledProtocols = arrayOf("TLSv1.3")
                cli.startHandshake()
                assertEquals("TLSv1.3", cli.session.protocol)
                val peer = cli.session.peerCertificates[0] as X509Certificate
                assertEquals(id.certificate, peer)
                assertEquals(42, cli.inputStream.read())
            }
            assertTrue(serverDone.await(5, TimeUnit.SECONDS))
            t.join(1000)
            if (serverErr != null) throw AssertionError("Server handshake failed", serverErr)
        }
    }
}
