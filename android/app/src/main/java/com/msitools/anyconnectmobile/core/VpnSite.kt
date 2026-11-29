package com.msitools.anyconnectmobile.core

data class VpnSite(
    val name: String,
    val server: String,
)

object VpnSiteCatalog {
    fun defaultSites(): List<VpnSite> = sites

    fun defaultSite(): VpnSite = requireNotNull(findPreferred(DEFAULT_SITE_NAME))

    fun smartCandidates(): List<VpnSite> = smartCandidateNames.mapNotNull(::findPreferred)

    /**
     * 按名字找站点。旧版本里被合并掉的重复站点名，对应到保留下来的同地址站点，
     * 这样升级前选过它们的用户仍连同一个服务器，不会被悄悄换成默认线路。
     */
    fun findPreferred(name: String): VpnSite? =
        sites.firstOrNull { it.name == name }
            ?: retiredSiteNames[name]?.let { kept -> sites.firstOrNull { it.name == kept } }

    private val smartCandidateNames = listOf(
        "22.日本",
        "21.韩国",
        "10.香港地区",
        "20.泰国",
        "24.美国",
        "23.澳大利亚",
        "25.英国",
    )

    // 每个服务器地址只保留一个名字：连接时只用地址，名字不同但地址相同就是同一条线路。
    // 与桌面端 internal/config 的 defaultVPNSites 保持一致。
    private val sites = listOf(
        VpnSite("01.国内专线-上海节点", "https://api008621.ciscovnp.com:10000"),
        VpnSite("03.国内专线-深圳节点", "https://api008620.ciscovnp.com:10000"),
        VpnSite("04.国内专线-北京节点", "https://api008610.ciscovnp.com:10000"),
        VpnSite("10.香港地区", "https://api0852.ciscovnp.com:10000"),
        VpnSite("11.台湾地区", "https://api0886.ciscovnp.com:10000"),
        VpnSite("19.印度尼西亚", "https://api0062.ciscovnp.com:10000"),
        VpnSite("20.泰国", "https://api0066.ciscovnp.com:10000"),
        VpnSite("21.韩国", "https://api0082.ciscovnp.com:10000"),
        VpnSite("22.日本", "https://api0081.ciscovnp.com:10000"),
        VpnSite("23.澳大利亚", "https://api0061.ciscovnp.com:10000"),
        VpnSite("24.美国", "https://api0001.ciscovnp.com:10000"),
        VpnSite("25.英国", "https://api0044.ciscovnp.com:10000"),
        VpnSite("27.土耳其", "https://api0090.ciscovnp.com:10000"),
        VpnSite("28.南非", "https://api0027.ciscovnp.com:10000"),
    )

    // 旧版本里与保留站点地址相同、已合并掉的站点名 -> 保留的站点名。
    private val retiredSiteNames = mapOf(
        "02.国内专线-杭州节点" to "01.国内专线-上海节点",
        "06.国内专线-徐州节点" to "01.国内专线-上海节点",
        "05.国内专线-贵州节点" to "03.国内专线-深圳节点",
        "26.加拿大" to "24.美国",
    )

    private const val DEFAULT_SITE_NAME = "22.日本"
}
