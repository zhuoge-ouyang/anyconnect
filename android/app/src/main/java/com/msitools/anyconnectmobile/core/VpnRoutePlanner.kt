package com.msitools.anyconnectmobile.core

import java.math.BigInteger

data class VpnRoutePlan(
    val includes: List<IpCidr>,
    val excludes: List<IpCidr>,
)

object VpnRoutePlanner {
    private val systemDirect = listOf(
        "0.0.0.0/8",
        "10.0.0.0/8",
        "100.64.0.0/10",
        "127.0.0.0/8",
        "169.254.0.0/16",
        "172.16.0.0/12",
        "192.0.0.0/24",
        "192.0.2.0/24",
        "192.168.0.0/16",
        "198.18.0.0/15",
        "198.51.100.0/24",
        "203.0.113.0/24",
        "224.0.0.0/4",
        "240.0.0.0/4",
        "::/128",
        "::1/128",
        "fc00::/7",
        "fe80::/10",
        "ff00::/8",
        "2001:db8::/32",
    ).map(IpCidr::parse)

    /**
     * @param tunnelRoutes 两种模式都必须走隧道的地址：VPN 的 DNS 和隧道自己的网段。
     * 排在最前面，换路由表时系统逐条添加，DNS 最先恢复。
     */
    fun create(
        mode: ConnectionMode,
        families: Set<IpFamily>,
        resolvedRules: Collection<IpCidr>,
        tunnelRoutes: Collection<IpCidr>,
        sdkInt: Int,
    ): VpnRoutePlan {
        require(families.isNotEmpty()) { "VPN did not provide an IP address" }
        val rules = IpCidrMath.collapse(resolvedRules.filter { it.family in families && !it.isLoopback() })
        val tunnel = tunnelRoutes.filter { it.family in families }.distinct()
        return when (mode) {
            ConnectionMode.DOMESTIC_DIRECT -> VpnRoutePlan(
                includes = (tunnel + rules).distinct(),
                excludes = emptyList(),
            )

            ConnectionMode.FOREIGN_DIRECT -> {
                val direct = IpCidrMath.collapse(systemDirect.filter { it.family in families } + rules)
                if (sdkInt >= 33) {
                    VpnRoutePlan(
                        includes = tunnel + families.sorted().map { IpCidr(BigInteger.ZERO, 0, it) },
                        // 同前缀的 excludeRoute 会覆盖 addRoute，更细的排除也会抢走隧道路由。
                        // 较宽的直连段仍保留，靠最长前缀使其中的 VPN DNS 走隧道。
                        excludes = direct.filterNot { candidate ->
                            candidate.isLoopback() || tunnel.any {
                                it.family == candidate.family && it.prefixLength > 0 &&
                                    it.prefixLength <= candidate.prefixLength && it.contains(candidate.address())
                            }
                        },
                    )
                } else {
                    VpnRoutePlan(
                        includes = tunnel + families.sorted().flatMap { IpCidrMath.complement(direct, it) },
                        excludes = emptyList(),
                    )
                }
            }
        }
    }

    /**
     * VpnService 收到回环地址会抛 "Bad address"，整条连接随之失败；回环流量本来就不经过 VPN，不需要路由。
     * 补集算法仍要把它算作直连，否则补出来的路由会覆盖到它。
     */
    private fun IpCidr.isLoopback(): Boolean = address().isLoopbackAddress
}
