package com.msitools.anyconnectmobile.core

enum class ConnectionMode(
    val label: String,
    val flowHint: String,
    val ruleTitle: String,
    val ruleHint: String,
) {
    DOMESTIC_DIRECT(
        label = "国内直连",
        flowHint = "默认直连，白名单走 VPN",
        ruleTitle = "国外 IP / 网址白名单",
        ruleHint = "这些目标通过 VPN 访问",
    ),
    FOREIGN_DIRECT(
        label = "VPN 优先",
        flowHint = "默认走 VPN，白名单直连",
        ruleTitle = "国内 IP / 网址白名单",
        ruleHint = "这些目标通过本地网络访问",
    );

    companion object {
        fun fromStored(value: String?): ConnectionMode = entries.firstOrNull { it.name == value } ?: DOMESTIC_DIRECT
    }
}
