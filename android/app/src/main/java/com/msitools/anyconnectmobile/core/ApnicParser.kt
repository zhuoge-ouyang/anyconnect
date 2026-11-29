package com.msitools.anyconnectmobile.core

import java.math.BigInteger

/** Parses only numeric CN allocation records; no DNS lookup is performed. */
object ApnicParser {
    fun parse(data: String): List<IpCidr> {
        val records = linkedSetOf<IpCidr>()
        data.lineSequence().forEachIndexed { index, rawLine ->
            val line = rawLine.trim()
            if (line.isEmpty() || line.startsWith('#')) return@forEachIndexed
            val parts = line.split('|')
            if (parts.size < 2 || parts[0] != "apnic" || parts[1] != "CN") return@forEachIndexed
            require(parts.size >= 3) { "APNIC 第 ${index + 1} 行缺少记录类型" }
            if (parts[2] != "ipv4" && parts[2] != "ipv6") return@forEachIndexed
            require(parts.size >= 7) { "APNIC 第 ${index + 1} 行记录不完整" }
            val cidr = try {
                when (parts[2]) {
                    "ipv4" -> {
                        require(parts[4].isNotEmpty() && parts[4].all { it in '0'..'9' }) {
                            "IPv4 地址数量无效"
                        }
                        val count = parts[4].toLongOrNull()
                        require(count != null && count in 1L..(1L shl 32) &&
                            java.lang.Long.bitCount(count) == 1) { "IPv4 地址数量无效" }
                        numericCidr(parts[3], 32 - java.lang.Long.numberOfTrailingZeros(count))
                    }
                    else -> {
                        require(parts[4].isNotEmpty() && parts[4].all { it in '0'..'9' }) {
                            "IPv6 前缀无效"
                        }
                        val prefix = parts[4].toIntOrNull()
                        require(prefix != null && prefix in 1..128) { "IPv6 前缀无效" }
                        require(parts[3].contains(':')) { "IPv6 地址无效" }
                        numericCidr(parts[3], prefix)
                    }
                }
            } catch (failure: IllegalArgumentException) {
                throw IllegalArgumentException("APNIC 第 ${index + 1} 行无效：${failure.message}", failure)
            }
            require(cidr.family == if (parts[2] == "ipv4") IpFamily.IPV4 else IpFamily.IPV6) {
                "APNIC 第 ${index + 1} 行地址类型不匹配"
            }
            records += cidr
        }
        require(records.isNotEmpty()) { "APNIC 数据中没有可用的中国 IP 记录" }
        return records.toList()
    }

    internal fun parseCachedCidr(raw: String): IpCidr {
        val parts = raw.split('/')
        require(parts.size == 2) { "缓存 CIDR 格式无效" }
        require(parts[1].isNotEmpty() && parts[1].all { it in '0'..'9' }) { "缓存 CIDR 前缀无效" }
        val prefix = parts[1].toIntOrNull() ?: error("缓存 CIDR 前缀无效")
        return numericCidr(parts[0], prefix)
    }

    private fun numericCidr(address: String, prefix: Int): IpCidr {
        val bytes = if (address.contains(':')) parseIpv6(address) else parseIpv4(address)
        val family = if (bytes.size == 4) IpFamily.IPV4 else IpFamily.IPV6
        require(prefix in 0..family.bitCount) { "CIDR 前缀无效" }
        val value = BigInteger(1, bytes)
        val size = BigInteger.ONE.shiftLeft(family.bitCount - prefix)
        require(value.mod(size) == BigInteger.ZERO) { "IP 地址未按 CIDR 网络边界对齐" }
        return IpCidr(value, prefix, family)
    }

    private fun parseIpv4(address: String): ByteArray {
        val parts = address.split('.')
        require(parts.size == 4) { "IPv4 地址无效" }
        return parts.map { part ->
            require(part.isNotEmpty() && part.length <= 3 && part.all { it in '0'..'9' } &&
                (part.length == 1 || !part.startsWith('0'))) { "IPv4 地址无效" }
            val number = part.toInt()
            require(number in 0..255) { "IPv4 地址无效" }
            number.toByte()
        }.toByteArray()
    }

    private fun parseIpv6(address: String): ByteArray {
        require(address.isNotEmpty() && address.all { it in "0123456789abcdefABCDEF:" }) {
            "IPv6 必须使用数字地址"
        }
        val compression = address.indexOf("::")
        val groups = if (compression >= 0) {
            require(compression == address.lastIndexOf("::")) { "IPv6 地址无效" }
            val left = address.substring(0, compression).takeIf(String::isNotEmpty)?.split(':').orEmpty()
            val right = address.substring(compression + 2).takeIf(String::isNotEmpty)?.split(':').orEmpty()
            require(left.size + right.size < 8) { "IPv6 压缩地址无效" }
            left + List(8 - left.size - right.size) { "0" } + right
        } else {
            address.split(':').also { require(it.size == 8) { "IPv6 地址无效" } }
        }
        return groups.flatMap { group ->
            require(group.length in 1..4) { "IPv6 地址组无效" }
            val value = group.toInt(16)
            listOf((value shr 8).toByte(), value.toByte())
        }.toByteArray()
    }
}
