package com.msitools.anyconnectmobile.service

import android.net.http.X509TrustManagerExtensions
import java.io.ByteArrayInputStream
import java.net.InetAddress
import java.security.KeyStore
import java.security.cert.CertificateExpiredException
import java.security.cert.CertificateFactory
import java.security.cert.CertificateNotYetValidException
import java.security.cert.X509Certificate
import java.util.Date
import java.util.Locale
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager

/** 服务器身份没核对上；此时账号和密码都还没有发出去。 */
internal class ServerIdentityException(problem: String, cause: Throwable? = null) : IllegalStateException(
    "服务器身份核对未通过（$problem），账号没有发出。请检查手机时间或换个网络再试，仍不行请联系服务商。",
    cause,
)

/**
 * 核对服务器证书：写的就是正在连接的地址、在有效期内、由系统信任的机构签发。三条都满足才继续，
 * 否则陌生 Wi-Fi 上的人可以冒充服务器，骗走 VPN 账号和密码。
 */
internal class ServerIdentity(
    private val checkIssuer: (chain: Array<X509Certificate>, host: String) -> Unit = systemTrust(),
    private val now: () -> Date = ::Date,
) {
    /** @param chain 服务器发来的证书（DER），第一张是它自己的，后面是中间证书。 */
    @Throws(ServerIdentityException::class)
    fun verify(host: String?, chain: List<ByteArray>) {
        val problem: String
        try {
            val certificates = chain.map(::parse).toTypedArray()
            val own = certificates.firstOrNull()
            if (own == null) {
                problem = "服务器没有出示证书"
            } else if (host.isNullOrBlank() || !covers(own, host)) {
                problem = "证书不属于 $host"
            } else {
                own.checkValidity(now())
                checkIssuer(certificates, host)
                return
            }
        } catch (failure: CertificateExpiredException) {
            throw ServerIdentityException("证书已过期", failure)
        } catch (failure: CertificateNotYetValidException) {
            throw ServerIdentityException("证书还没生效", failure)
        } catch (failure: Exception) {
            // 这里由引擎回调，异常不能漏出去；凡是核对不下去的都按不可信处理。
            throw ServerIdentityException("证书不是可信机构签发的", failure)
        }
        throw ServerIdentityException(problem)
    }

    private fun parse(der: ByteArray): X509Certificate =
        CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(der)) as X509Certificate

    private fun covers(certificate: X509Certificate, host: String): Boolean {
        val names = certificate.subjectAlternativeNames.orEmpty()
        if (host.none { it.isLetter() } || ':' in host) {
            val address = InetAddress.getByName(host)
            return names.any { it[0] == IP_ADDRESS && InetAddress.getByName(it[1] as String) == address }
        }
        return names.any { it[0] == DNS_NAME && dnsNameCovers(it[1] as String, host) }
    }

    internal companion object {
        // RFC 5280 里 subjectAltName 的类型编号。
        private const val DNS_NAME = 2
        private const val IP_ADDRESS = 7

        /** 通配符只顶替最左边一级：*.example.com 认 a.example.com，不认 example.com 和 a.b.example.com。 */
        fun dnsNameCovers(pattern: String, host: String): Boolean {
            val rule = pattern.removeSuffix(".").lowercase(Locale.ROOT)
            val name = host.removeSuffix(".").lowercase(Locale.ROOT)
            if (!rule.startsWith("*.")) return name == rule
            val parent = rule.substring(2)
            return '.' in parent && name.substringBefore('.').isNotEmpty() && name.substringAfter('.', "") == parent
        }

        fun systemTrust(): (Array<X509Certificate>, String) -> Unit {
            val factory = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
            factory.init(null as KeyStore?)
            val trust = X509TrustManagerExtensions(factory.trustManagers.filterIsInstance<X509TrustManager>().first())
            return { chain, host -> trust.checkServerTrusted(chain, "GENERIC", host) }
        }
    }
}
