package com.msitools.anyconnectmobile.core

import java.net.IDN
import java.net.URI
import java.net.URISyntaxException

object RuleInputValidator {
    private val aliases = setOf("google", "谷歌", "goole", "youtube")
    private val domainLabel = Regex("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?")
    private val hexGroup = Regex("[0-9a-fA-F]{1,4}")

    private data class Result(val normalized: String? = null, val error: String? = null)

    fun validate(raw: String): String? {
        val items = split(raw)
        if (items.isEmpty()) return "请输入域名、网址、IP 地址或 CIDR"
        for ((index, item) in items.withIndex()) {
            val error = parse(item).error
            if (error != null) return "第 ${index + 1} 条规则：$error"
        }
        return null
    }

    fun normalize(raw: String): String {
        val items = split(raw)
        require(items.isNotEmpty()) { "请输入域名、网址、IP 地址或 CIDR" }
        return items.mapIndexed { index, item ->
            val result = parse(item)
            require(result.error == null) { "第 ${index + 1} 条规则：${result.error}" }
            requireNotNull(result.normalized)
        }.joinToString("\n")
    }

    private fun split(raw: String): List<String> = raw.lineSequence()
        .flatMap { it.split(',', '，', ';', '；').asSequence() }
        .map { it.substringBefore("#").trim().trimEnd(',') }
        .filter { it.isNotEmpty() }
        .toList()

    private fun parse(item: String): Result {
        if (item.any(Char::isWhitespace)) return invalid("规则中不能包含空白字符")
        val lower = item.lowercase()
        if (lower in aliases) return Result(normalized = lower)
        if (item.contains("://")) return parseUrl(item)
        if (item.contains('/')) return parseCidr(item)
        if (item.contains(':')) {
            return if (isIpv6(item)) Result(normalized = lower) else invalid("IPv6 地址格式不正确")
        }
        return parseHost(item)
    }

    private fun parseUrl(item: String): Result {
        val uri = try {
            URI(item)
        } catch (_: URISyntaxException) {
            return invalid("网址格式不正确")
        }
        if (uri.scheme?.lowercase() !in setOf("http", "https")) {
            return invalid("网址仅支持 http:// 和 https://")
        }
        val authority = uri.rawAuthority ?: return invalid("网址必须包含完整域名或 IP 地址")
        if (authority.contains('@') || uri.rawUserInfo != null) {
            return invalid("网址不能包含用户名或密码")
        }
        val host: String
        val port: String?
        if (authority.startsWith('[')) {
            val closing = authority.indexOf(']')
            if (closing < 0) return invalid("网址中的 IPv6 地址格式不正确")
            host = authority.substring(1, closing)
            if (!isIpv6(host)) return invalid("网址中的 IPv6 地址格式不正确")
            val suffix = authority.substring(closing + 1)
            if (suffix.isNotEmpty() && !suffix.startsWith(':')) return invalid("网址端口格式不正确")
            port = suffix.takeIf { it.isNotEmpty() }?.substring(1)
        } else {
            val colon = authority.indexOf(':')
            host = if (colon < 0) authority else authority.substring(0, colon)
            port = if (colon < 0) null else authority.substring(colon + 1)
        }
        if (port != null && (port.isEmpty() || !port.all(Char::isDigit) || port.toIntOrNull() !in 0..65_535)) {
            return invalid("网址端口必须是 0 到 65535 的整数")
        }
        return if (authority.startsWith('[')) Result(normalized = host.lowercase()) else parseHost(host)
    }

    private fun parseCidr(item: String): Result {
        val parts = item.split('/')
        if (parts.size != 2) return invalid("CIDR 格式应为 IP 地址/前缀长度；网址请添加 https://")
        val address = parts[0]
        val maxPrefix = when {
            isIpv4(address) -> 32
            isIpv6(address) -> 128
            else -> return invalid("CIDR 必须使用合法的 IPv4 或 IPv6 地址；网址请添加 https://")
        }
        val prefix = parts[1].takeIf { it.isNotEmpty() && it.all(Char::isDigit) }?.toIntOrNull()
        if (prefix == null || prefix !in 0..maxPrefix) {
            return invalid("CIDR 前缀长度必须在 0 到 $maxPrefix 之间")
        }
        if (maxPrefix == 128 && isIpv4MappedIpv6(address)) {
            return invalid("IPv4 映射 IPv6 地址的 CIDR 不受支持，请使用普通 IPv4/CIDR")
        }
        return Result(normalized = "${address.lowercase()}/$prefix")
    }

    private fun parseHost(host: String): Result {
        if (host.isEmpty()) return invalid("域名或 IP 地址不能为空")
        if (host.all { it.isDigit() || it == '.' }) {
            return if (isIpv4(host)) Result(normalized = host) else invalid("IPv4 地址格式不正确")
        }
        val ascii = try {
            IDN.toASCII(host.removeSuffix("."), IDN.USE_STD3_ASCII_RULES).lowercase()
        } catch (_: IllegalArgumentException) {
            return invalid("域名格式不正确")
        }
        val labels = ascii.split('.')
        if (ascii.length > 253 || labels.size < 2 || labels.any { !domainLabel.matches(it) } || labels.last().all(Char::isDigit)) {
            return invalid("请输入完整域名，例如 example.com")
        }
        if (labels.any { it.startsWith("xn--") && IDN.toUnicode(it) == it }) {
            return invalid("国际化域名格式不正确")
        }
        return Result(normalized = ascii)
    }

    private fun isIpv4(address: String): Boolean {
        val octets = address.split('.')
        return octets.size == 4 && octets.all { octet ->
            octet.length in 1..3 && octet.all { it in '0'..'9' } &&
                (octet.length == 1 || !octet.startsWith('0')) && octet.toInt() in 0..255
        }
    }

    private fun isIpv6(address: String): Boolean {
        if (!address.contains(':') || address.any { it !in "0123456789abcdefABCDEF:." }) return false
        val compression = address.indexOf("::")
        if (compression != address.lastIndexOf("::")) return false
        val parts = if (compression >= 0) {
            val left = address.substring(0, compression)
            val right = address.substring(compression + 2)
            (if (left.isEmpty()) emptyList() else left.split(':')) +
                (if (right.isEmpty()) emptyList() else right.split(':'))
        } else {
            address.split(':')
        }
        var units = 0
        for ((index, part) in parts.withIndex()) {
            if (part.contains('.')) {
                if (index != parts.lastIndex || !address.endsWith(part) || !isIpv4(part)) return false
                units += 2
            } else {
                if (!hexGroup.matches(part)) return false
                units += 1
            }
        }
        return if (compression >= 0) units < 8 else units == 8
    }

    /** Called only after numeric IPv6 validation; never resolves an address. */
    private fun isIpv4MappedIpv6(address: String): Boolean {
        fun words(part: String): List<Int> = if (part.isEmpty()) emptyList() else {
            part.split(':').flatMap { group ->
                if (group.contains('.')) {
                    val octets = group.split('.').map(String::toInt)
                    listOf((octets[0] shl 8) or octets[1], (octets[2] shl 8) or octets[3])
                } else {
                    listOf(group.toInt(16))
                }
            }
        }
        val compression = address.indexOf("::")
        val expanded = if (compression >= 0) {
            val left = words(address.substring(0, compression))
            val right = words(address.substring(compression + 2))
            left + List(8 - left.size - right.size) { 0 } + right
        } else {
            words(address)
        }
        return expanded.take(5).all { it == 0 } && expanded[5] == 0xffff
    }

    private fun invalid(message: String) = Result(error = message)
}
