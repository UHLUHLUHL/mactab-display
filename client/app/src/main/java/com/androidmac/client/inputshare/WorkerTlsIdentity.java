package com.androidmac.client.inputshare;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.math.BigInteger;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.MessageDigest;
import java.security.Principal;
import java.security.PrivateKey;
import java.security.SecureRandom;
import java.security.Signature;
import java.security.cert.CertificateFactory;
import java.security.cert.X509Certificate;
import java.security.spec.ECGenParameterSpec;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.Locale;
import java.util.TimeZone;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLEngine;
import javax.net.ssl.SSLServerSocket;
import javax.net.ssl.X509ExtendedKeyManager;

/**
 * Ephemeral in-memory EC P-256 TLS 1.3 identity for [InputWorkerService] (uid=2000).
 * Keeps the direct input TLS server inside the Shizuku shell process (/system/uid_0),
 * immune to Samsung One UI OLAF / Freecess app-cgroup freezes and background CPU throttling.
 * Its SHA-256 certificate fingerprint is pinned on the Mac via the authenticated mTLS control handoff.
 */
final class WorkerTlsIdentity {
    private static final String ALIAS = "mactab-worker-tls";
    private final PrivateKey privateKey;
    private final X509Certificate certificate;
    private final String fingerprint;

    WorkerTlsIdentity() throws Exception {
        KeyPairGenerator kpg = KeyPairGenerator.getInstance("EC");
        kpg.initialize(new ECGenParameterSpec("secp256r1"), new SecureRandom());
        KeyPair kp = kpg.generateKeyPair();
        this.privateKey = kp.getPrivate();
        this.certificate = buildSelfSignedCert(kp);
        this.fingerprint = sha256Hex(this.certificate.getEncoded());
    }

    String getFingerprint() {
        return fingerprint;
    }

    X509Certificate getCertificate() {
        return certificate;
    }

    SSLServerSocket createServerSocket(int port) throws Exception {
        X509ExtendedKeyManager km = new X509ExtendedKeyManager() {
            @Override public String[] getClientAliases(String keyType, Principal[] issuers) { return null; }
            @Override public String chooseClientAlias(String[] keyType, Principal[] issuers, Socket socket) { return null; }
            @Override public String[] getServerAliases(String keyType, Principal[] issuers) { return new String[]{ALIAS}; }
            @Override public String chooseServerAlias(String keyType, Principal[] issuers, Socket socket) { return ALIAS; }
            @Override public X509Certificate[] getCertificateChain(String alias) { return new X509Certificate[]{certificate}; }
            @Override public PrivateKey getPrivateKey(String alias) { return privateKey; }
            @Override public String chooseEngineServerAlias(String keyType, Principal[] issuers, SSLEngine engine) { return ALIAS; }
        };
        SSLContext ctx = SSLContext.getInstance("TLSv1.3");
        ctx.init(new X509ExtendedKeyManager[]{km}, null, null);
        SSLServerSocket srv = (SSLServerSocket) ctx.getServerSocketFactory().createServerSocket(port);
        srv.setReuseAddress(true);
        srv.setEnabledProtocols(new String[]{"TLSv1.3"});
        return srv;
    }

    private static X509Certificate buildSelfSignedCert(KeyPair kp) throws Exception {
        // OID 1.2.840.10045.4.3.2 (ecdsa-with-SHA256) — RFC 5758 omits parameters
        byte[] sigAlg = derSequence(derOid(new byte[]{0x2a, (byte) 0x86, 0x48, (byte) 0xce, 0x3d, 0x04, 0x03, 0x02}));

        byte[] serialBytes = new byte[16];
        new SecureRandom().nextBytes(serialBytes);
        serialBytes[0] = (byte) ((serialBytes[0] & 0x7f) | 0x01);
        byte[] serial = derInteger(new BigInteger(1, serialBytes));

        // CN=MacTab InputWorker (OID 2.5.4.3)
        byte[] cnAttr = derSequence(
                derOid(new byte[]{0x55, 0x04, 0x03}),
                derTag(0x0c, "MacTab InputWorker".getBytes(StandardCharsets.UTF_8))
        );
        byte[] name = derSequence(derTag(0x31, cnAttr));

        long now = System.currentTimeMillis();
        byte[] validity = derSequence(
                derUtcTime(now - 86_400_000L),
                derUtcTime(now + 365L * 86_400_000L)
        );

        byte[] spki = kp.getPublic().getEncoded();

        // Extensions: BasicConstraints (cA=false), KeyUsage (digitalSignature), EKU (serverAuth)
        byte[] extBasicConstraints = derSequence(
                derOid(new byte[]{0x55, 0x1d, 0x13}),
                new byte[]{0x01, 0x01, (byte) 0xff}, // BOOLEAN TRUE (critical)
                derTag(0x04, derSequence())
        );
        byte[] extKeyUsage = derSequence(
                derOid(new byte[]{0x55, 0x1d, 0x0f}),
                new byte[]{0x01, 0x01, (byte) 0xff}, // BOOLEAN TRUE (critical)
                derTag(0x04, derBitString(new byte[]{(byte) 0x80}, 7))
        );
        byte[] extEku = derSequence(
                derOid(new byte[]{0x55, 0x1d, 0x25}),
                derTag(0x04, derSequence(derOid(new byte[]{0x2b, 0x06, 0x01, 0x05, 0x05, 0x07, 0x03, 0x01})))
        );
        byte[] extensions = derTag(0xa3, derSequence(extBasicConstraints, extKeyUsage, extEku));

        byte[] version = derTag(0xa0, derInteger(BigInteger.valueOf(2))); // v3
        byte[] tbs = derSequence(version, serial, sigAlg, name, validity, name, spki, extensions);

        Signature signer = Signature.getInstance("SHA256withECDSA");
        signer.initSign(kp.getPrivate());
        signer.update(tbs);
        byte[] sig = signer.sign();

        byte[] certDer = derSequence(tbs, sigAlg, derBitString(sig, 0));
        CertificateFactory cf = CertificateFactory.getInstance("X.509");
        return (X509Certificate) cf.generateCertificate(new ByteArrayInputStream(certDer));
    }

    private static byte[] derSequence(byte[]... items) {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        for (byte[] item : items) {
            out.write(item, 0, item.length);
        }
        return derTag(0x30, out.toByteArray());
    }

    private static byte[] derOid(byte[] oidBytes) {
        return derTag(0x06, oidBytes);
    }

    private static byte[] derInteger(BigInteger value) {
        return derTag(0x02, value.toByteArray());
    }

    private static byte[] derBitString(byte[] content, int unusedBits) {
        byte[] buf = new byte[content.length + 1];
        buf[0] = (byte) (unusedBits & 0xff);
        System.arraycopy(content, 0, buf, 1, content.length);
        return derTag(0x03, buf);
    }

    private static byte[] derUtcTime(long epochMs) {
        SimpleDateFormat fmt = new SimpleDateFormat("yyMMddHHmmss'Z'", Locale.US);
        fmt.setTimeZone(TimeZone.getTimeZone("UTC"));
        return derTag(0x17, fmt.format(new Date(epochMs)).getBytes(StandardCharsets.US_ASCII));
    }

    private static byte[] derTag(int tag, byte[] content) {
        ByteArrayOutputStream out = new ByteArrayOutputStream(content.length + 6);
        out.write(tag);
        int len = content.length;
        if (len < 128) {
            out.write(len);
        } else if (len < 256) {
            out.write(0x81);
            out.write(len);
        } else if (len < 65536) {
            out.write(0x82);
            out.write((len >> 8) & 0xff);
            out.write(len & 0xff);
        } else {
            out.write(0x83);
            out.write((len >> 16) & 0xff);
            out.write((len >> 8) & 0xff);
            out.write(len & 0xff);
        }
        out.write(content, 0, content.length);
        return out.toByteArray();
    }

    private static String sha256Hex(byte[] bytes) throws Exception {
        byte[] digest = MessageDigest.getInstance("SHA-256").digest(bytes);
        StringBuilder sb = new StringBuilder(digest.length * 2);
        for (byte b : digest) {
            sb.append(Character.forDigit((b >> 4) & 0xf, 16));
            sb.append(Character.forDigit(b & 0xf, 16));
        }
        return sb.toString();
    }
}
