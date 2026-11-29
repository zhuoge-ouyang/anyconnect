package com.msitools.anyconnectmobile.core

import android.content.Context
import android.util.AtomicFile
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

data class ChinaIpDatabaseStatus(
    val count: Int,
    val updatedAtMs: Long,
    val source: String,
)

/** Download/cache metadata only. This database does not alter Android VPN routes. */
class ChinaIpDatabase internal constructor(
    private val cacheFile: File,
    private val download: () -> ByteArray,
    private val nowMs: () -> Long,
) {
    constructor(context: Context) : this(
        File(context.filesDir, "china_ip_list.txt"),
        ::downloadApnic,
        System::currentTimeMillis,
    )

    @Throws(IOException::class)
    fun readStatus(): ChinaIpDatabaseStatus? = synchronized(cacheLock) {
        if (!cacheFile.exists() && !File("${cacheFile.path}.bak").exists()) return null
        val data = AtomicFile(cacheFile).openRead().use(::readBounded).toString(Charsets.UTF_8)
        var savedAt: Long? = null
        var source: String? = null
        val cidrs = linkedSetOf<IpCidr>()
        try {
            data.lineSequence().forEach { raw ->
                val line = raw.trim()
                when {
                    line.startsWith(SAVED_AT_PREFIX) -> {
                        require(savedAt == null) { "缓存更新时间重复" }
                        savedAt = line.removePrefix(SAVED_AT_PREFIX).toLongOrNull()
                        require(savedAt != null && savedAt!! > 0L) { "缓存更新时间无效" }
                    }
                    line.startsWith(SOURCE_PREFIX) -> {
                        require(source == null) { "缓存来源重复" }
                        source = line.removePrefix(SOURCE_PREFIX)
                        require(source == SOURCE) { "缓存来源无效" }
                    }
                    line.isEmpty() || line.startsWith('#') -> Unit
                    else -> cidrs += ApnicParser.parseCachedCidr(line)
                }
            }
            require(savedAt != null && source == SOURCE && cidrs.isNotEmpty()) { "缓存记录不完整" }
        } catch (failure: IllegalArgumentException) {
            throw IOException("IP 数据库缓存损坏：${failure.message}", failure)
        } catch (failure: IllegalStateException) {
            throw IOException("IP 数据库缓存损坏：${failure.message}", failure)
        }
        return ChinaIpDatabaseStatus(cidrs.size, savedAt!!, SOURCE)
    }

    /** Synchronous network operation; callers must run this off the UI thread. */
    @Throws(IOException::class)
    fun update(): ChinaIpDatabaseStatus = synchronized(cacheLock) {
        val bytes = download()
        if (bytes.size > MAX_DATA_BYTES) throw IOException("APNIC 数据超过长度上限")
        val cidrs = try {
            ApnicParser.parse(bytes.toString(Charsets.UTF_8))
        } catch (failure: IllegalArgumentException) {
            throw IOException("APNIC 数据校验失败：${failure.message}", failure)
        }
        val savedAt = nowMs()
        if (savedAt <= 0L) throw IOException("无法取得有效的保存时间")
        val payload = buildString {
            append("# China IPv4/IPv6 ranges from APNIC\n")
            append(SOURCE_PREFIX).append(SOURCE).append('\n')
            append(SAVED_AT_PREFIX).append(savedAt).append('\n')
            cidrs.forEach { append(it).append('\n') }
        }.toByteArray(Charsets.UTF_8)
        if (payload.size > MAX_DATA_BYTES) throw IOException("IP 数据库缓存超过长度上限")
        val parent = cacheFile.parentFile ?: throw IOException("IP 数据库缓存目录无效")
        if (!parent.isDirectory && !parent.mkdirs()) throw IOException("无法创建 IP 数据库缓存目录")
        val atomicFile = AtomicFile(cacheFile)
        val stream = atomicFile.startWrite()
        try {
            stream.write(payload)
            atomicFile.finishWrite(stream)
        } catch (failure: IOException) {
            atomicFile.failWrite(stream)
            throw IOException("IP 数据库保存失败：${failure.message}", failure)
        }
        val stored = atomicFile.openRead().use(::readBounded)
        if (!stored.contentEquals(payload)) throw IOException("IP 数据库保存校验失败")
        return ChinaIpDatabaseStatus(cidrs.size, savedAt, SOURCE)
    }

    companion object {
        // Activity recreation may create another database object while an update is running.
        private val cacheLock = Any()
        const val SOURCE = "https://ftp.apnic.net/apnic/stats/apnic/delegated-apnic-latest"
        internal const val MAX_DATA_BYTES = 16 * 1024 * 1024
        private const val SOURCE_PREFIX = "# source="
        private const val SAVED_AT_PREFIX = "# saved_at_ms="

        private fun downloadApnic(): ByteArray {
            val connection = (URL(SOURCE).openConnection() as HttpURLConnection).apply {
                connectTimeout = 15_000
                readTimeout = 20_000
                useCaches = false
                instanceFollowRedirects = false
                setRequestProperty("Accept", "text/plain")
            }
            return try {
                val status = connection.responseCode
                if (status != HttpURLConnection.HTTP_OK) throw IOException("APNIC 返回 HTTP $status")
                if (connection.contentLengthLong > MAX_DATA_BYTES) throw IOException("APNIC 数据超过长度上限")
                connection.inputStream.use(::readBounded)
            } finally {
                connection.disconnect()
            }
        }

        private fun readBounded(input: InputStream): ByteArray {
            val result = ByteArrayOutputStream()
            val buffer = ByteArray(8_192)
            while (true) {
                val read = input.read(buffer)
                if (read < 0) break
                if (result.size() + read > MAX_DATA_BYTES) throw IOException("IP 数据超过长度上限")
                result.write(buffer, 0, read)
            }
            return result.toByteArray()
        }
    }
}
