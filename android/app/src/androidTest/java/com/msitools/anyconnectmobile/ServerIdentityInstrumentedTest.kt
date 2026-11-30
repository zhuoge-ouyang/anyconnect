package com.msitools.anyconnectmobile

import androidx.test.ext.junit.runners.AndroidJUnit4
import com.msitools.anyconnectmobile.service.ServerIdentity
import java.security.KeyStore
import java.security.cert.X509Certificate
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ServerIdentityInstrumentedTest {
    /** 线路证书由 DigiCert Global Root G2 担保；手机必须自带并认得它，否则所有线路都连不上。 */
    @Test
    fun phoneTrustsTheAuthorityBehindTheLines() {
        val phone = KeyStore.getInstance("AndroidCAStore").apply { load(null) }
        val authority = phone.aliases().asSequence()
            .filter { it.startsWith("system:") }
            .map { phone.getCertificate(it) as X509Certificate }
            .first { "CN=DigiCert Global Root G2" in it.subjectX500Principal.name }
        ServerIdentity.systemTrust()(arrayOf(authority), "api.example.com")
    }
}
