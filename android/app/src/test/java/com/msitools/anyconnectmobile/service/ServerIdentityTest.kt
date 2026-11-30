package com.msitools.anyconnectmobile.service

import java.io.ByteArrayInputStream
import java.security.KeyStore
import java.security.cert.CertificateFactory
import java.util.Base64
import java.util.Date
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

class ServerIdentityTest {
    @Test
    fun acceptsTheServerItWasIssuedFor() {
        val identity = identity()
        for (host in listOf("vpn.example.com", "tokyo.vpn.example.com", "TOKYO.VPN.example.com", "192.0.2.7")) {
            identity.verify(host, listOf(SERVER))
        }
    }

    @Test
    fun rejectsOtherHosts() {
        for (host in listOf("example.com", "a.b.vpn.example.com", "evilvpn.example.com", "192.0.2.8", "", null)) {
            assertRejected("证书不属于", identity(), host, listOf(SERVER))
        }
    }

    /** 冒充者可以自己签一张写着同样名字的证书，但没有受信任的机构担保。 */
    @Test
    fun rejectsAnIssuerTheSystemDoesNotTrust() {
        val publicAuthorities = identity(trust = trustManager(null))
        assertRejected("不是可信机构签发", publicAuthorities, "vpn.example.com", listOf(SERVER))
        assertRejected("不是可信机构签发", publicAuthorities, "vpn.example.com", listOf(SERVER, AUTHORITY))
    }

    @Test
    fun rejectsCertificatesOutsideTheirValidity() {
        assertRejected("已过期", identity(now = Date(4_800_000_000_000L)), "vpn.example.com", listOf(SERVER))
        assertRejected("还没生效", identity(now = Date(1_500_000_000_000L)), "vpn.example.com", listOf(SERVER))
    }

    @Test
    fun rejectsMissingOrBrokenCertificates() {
        assertRejected("没有出示证书", identity(), "vpn.example.com", emptyList())
        assertRejected("不是可信机构签发", identity(), "vpn.example.com", listOf(byteArrayOf(1, 2, 3)))
    }

    @Test
    fun wildcardCoversExactlyOneLevel() {
        assertTrue(ServerIdentity.dnsNameCovers("*.ciscovnp.com", "api0081.ciscovnp.com"))
        assertTrue(ServerIdentity.dnsNameCovers("*.ciscovnp.com", "api0081.ciscovnp.com."))
        assertTrue(ServerIdentity.dnsNameCovers("CiscoVnp.com", "ciscovnp.COM"))
        for (host in listOf("ciscovnp.com", ".ciscovnp.com", "a.b.ciscovnp.com", "evilciscovnp.com", "api.ciscovnp.com.evil.com")) {
            assertFalse(host, ServerIdentity.dnsNameCovers("*.ciscovnp.com", host))
        }
        assertFalse(ServerIdentity.dnsNameCovers("*.com", "ciscovnp.com"))
        assertFalse(ServerIdentity.dnsNameCovers("*", "ciscovnp.com"))
        assertFalse(ServerIdentity.dnsNameCovers("api*.ciscovnp.com", "api0081.ciscovnp.com"))
    }

    private fun assertRejected(reason: String, identity: ServerIdentity, host: String?, chain: List<ByteArray>) {
        try {
            identity.verify(host, chain)
        } catch (failure: ServerIdentityException) {
            assertTrue(failure.message, failure.message.orEmpty().contains(reason))
            assertTrue(failure.message, failure.message.orEmpty().contains("账号没有发出"))
            return
        }
        fail("$host was accepted")
    }

    private fun identity(
        trust: X509TrustManager = trustManager(AUTHORITY),
        now: Date = Date(1_800_000_000_000L),
    ) = ServerIdentity(checkIssuer = { chain, _ -> trust.checkServerTrusted(chain, "ECDHE_ECDSA") }, now = { now })

    /** @param authority 只信任这一家；null 表示开发机自带的公开机构。 */
    private fun trustManager(authority: ByteArray?): X509TrustManager {
        val keys = authority?.let { der ->
            val certificate = CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(der))
            KeyStore.getInstance(KeyStore.getDefaultType()).apply { load(null, null); setCertificateEntry("authority", certificate) }
        }
        val factory = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(keys) }
        return factory.trustManagers.filterIsInstance<X509TrustManager>().first()
    }

    private companion object {
        // 只为测试生成的一对证书，私钥没有保留；2020～2120 年有效。
        val AUTHORITY: ByteArray = der(
            """
            MIIBrzCCAVWgAwIBAgIUaOVdLtv1NnIJJtyGO/eNtxnRadUwCgYIKoZIzj0EAwIw
            JDEiMCAGA1UEAwwZQW55Q29ubmVjdCBNb2JpbGUgVGVzdCBDQTAgFw0yMDAxMDEw
            MDAwMDBaGA8yMTIwMDEwMTAwMDAwMFowJDEiMCAGA1UEAwwZQW55Q29ubmVjdCBN
            b2JpbGUgVGVzdCBDQTBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABL3yfBaFn2fh
            8bI44Ej1RrLKLcbEmPl4IAEGMCFo89e6bg6m1ZrlYMx+arx//83uoiHz+AG8+1pO
            RwFNFYlvsVCjYzBhMB0GA1UdDgQWBBSc1/ZH9svTeb+Tigg+TYKhGMv2MDAfBgNV
            HSMEGDAWgBSc1/ZH9svTeb+Tigg+TYKhGMv2MDAPBgNVHRMBAf8EBTADAQH/MA4G
            A1UdDwEB/wQEAwIBBjAKBggqhkjOPQQDAgNIADBFAiEA3PB/Wsore/7d6adr2RCt
            //Aobt0aAEVtSO0V8brVtjcCICPkqksykczjsjSbP5kWYoU3sKLyJh3qywAqFtNH
            EQOl
            """,
        )

        /** 写着 *.vpn.example.com、vpn.example.com 和 192.0.2.7，由 [AUTHORITY] 签发。 */
        val SERVER: ByteArray = der(
            """
            MIIB7zCCAZWgAwIBAgIUX1DxcDumJ8K5vgATDnIhOd1RtEowCgYIKoZIzj0EAwIw
            JDEiMCAGA1UEAwwZQW55Q29ubmVjdCBNb2JpbGUgVGVzdCBDQTAgFw0yMDAxMDEw
            MDAwMDBaGA8yMTIwMDEwMTAwMDAwMFowITEfMB0GA1UEAwwWQW55Q29ubmVjdCBN
            b2JpbGUgVGVzdDBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABBVu9DYx51KpoSe4
            Kf1SiiQFSinxan9sDHwvSzvuBmDjdb9qci2QYYApuMQKiFnz57BVAvbzClWhAjSe
            kwhn8k2jgaUwgaIwMwYDVR0RBCwwKoIRKi52cG4uZXhhbXBsZS5jb22CD3Zwbi5l
            eGFtcGxlLmNvbYcEwAACBzAJBgNVHRMEAjAAMAsGA1UdDwQEAwIFoDATBgNVHSUE
            DDAKBggrBgEFBQcDATAdBgNVHQ4EFgQUBITqyGKbDG/aiRxmw6TyPb3dCykwHwYD
            VR0jBBgwFoAUnNf2R/bL03m/k4oIPk2CoRjL9jAwCgYIKoZIzj0EAwIDSAAwRQIh
            AMUc2EMya4LKXdf1JmEAk0VSrOLlRK7yE1z/VkrkoInOAiBtkUSUkHIWqC76+iEZ
            Fp7nS0EZsnvSTDbziOwuQdWkZA==
            """,
        )

        fun der(base64: String): ByteArray = Base64.getMimeDecoder().decode(base64.trimIndent())
    }
}
