package com.msitools.anyconnectmobile.service

import org.infradead.libopenconnect.LibOpenConnect

/** 原生库体积大，只在真正要用时加载一次。 */
object OpenConnectInfo {
    private val library by lazy { System.loadLibrary("openconnect") }

    fun load() = library

    val versionSummary: String by lazy {
        runCatching {
            load()
            "OpenConnect: ${LibOpenConnect.getVersion()}"
        }.getOrElse { error ->
            "OpenConnect native load failed: ${error.javaClass.simpleName}: ${error.message}"
        }
    }
}
