package com.msitools.anyconnectmobile.core

import android.content.Context

data class ClientSettings(
    val username: String,
    val password: String,
    val siteName: String,
    val siteServer: String,
    val mode: ConnectionMode,
    val customRules: Map<ConnectionMode, String>,
    val lastMessage: String,
    val smartModeActive: Boolean,
    val normalSite: VpnSite?,
)

/** 智能选线要记住的东西；单独成接口，状态机才能脱离 Android 测试。 */
interface SmartSelectionStore {
    fun saveSmartTransaction(transaction: SmartSelectionTransaction)
    fun loadSmartTransaction(): SmartSelectionTransaction?
    fun clearSmartTransaction()
    fun acceptSmartSelection(original: VpnSite, recommended: VpnSite)
    fun loadSmartHistory(): Map<String, SmartHealthRecord>
    fun recordSmartResult(site: String, metrics: SmartSelectionPolicy.Metrics, success: Boolean)
}

class ClientPreferences(context: Context) : SmartSelectionStore {
    private val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    fun load(): ClientSettings = ClientSettings(
        username = string(KEY_USERNAME),
        password = string(KEY_PASSWORD),
        siteName = string(KEY_SITE_NAME).ifEmpty { VpnSiteCatalog.defaultSite().name },
        siteServer = string(KEY_SITE_SERVER),
        mode = ConnectionMode.fromStored(prefs.getString(KEY_MODE, null)),
        customRules = ConnectionMode.entries.associateWith { string(rulesKey(it)) },
        lastMessage = string(KEY_LAST_MESSAGE),
        smartModeActive = prefs.getBoolean(KEY_SMART_MODE_ACTIVE, false),
        normalSite = siteOrNull(KEY_NORMAL_SITE_NAME, KEY_NORMAL_SITE_SERVER),
    )

    fun saveAccount(username: String, password: String) {
        prefs.edit().putString(KEY_USERNAME, username).putString(KEY_PASSWORD, password).apply()
    }

    /** 亲手选定一条线路，等于放弃智能选线留下的“常用线路”。 */
    fun saveSite(site: VpnSite) {
        prefs.edit()
            .putString(KEY_SITE_NAME, site.name)
            .putString(KEY_SITE_SERVER, site.server)
            .putBoolean(KEY_SMART_MODE_ACTIVE, false)
            .remove(KEY_NORMAL_SITE_NAME)
            .remove(KEY_NORMAL_SITE_SERVER)
            .apply()
    }

    fun saveMode(mode: ConnectionMode) {
        prefs.edit().putString(KEY_MODE, mode.name).apply()
    }

    fun saveRules(mode: ConnectionMode, rules: String) {
        prefs.edit().putString(rulesKey(mode), rules).apply()
    }

    fun saveLastMessage(message: String) {
        prefs.edit().putString(KEY_LAST_MESSAGE, message).apply()
    }

    override fun saveSmartTransaction(transaction: SmartSelectionTransaction) {
        prefs.edit()
            .putBoolean(KEY_SMART_TX_PENDING, true)
            .putString(KEY_SMART_TX_SITE_NAME, transaction.originalSite.name)
            .putString(KEY_SMART_TX_SITE_SERVER, transaction.originalSite.server)
            .putString(KEY_SMART_TX_MODE, transaction.originalMode.name)
            .apply()
    }

    override fun loadSmartTransaction(): SmartSelectionTransaction? {
        if (!prefs.getBoolean(KEY_SMART_TX_PENDING, false)) return null
        return SmartSelectionTransaction(
            originalSite = siteOrNull(KEY_SMART_TX_SITE_NAME, KEY_SMART_TX_SITE_SERVER) ?: return null,
            originalMode = ConnectionMode.fromStored(prefs.getString(KEY_SMART_TX_MODE, null)),
        )
    }

    override fun clearSmartTransaction() {
        prefs.edit().putBoolean(KEY_SMART_TX_PENDING, false).apply()
    }

    override fun acceptSmartSelection(original: VpnSite, recommended: VpnSite) {
        val settings = load()
        val normal = settings.normalSite?.takeIf { settings.smartModeActive } ?: original
        prefs.edit()
            .putBoolean(KEY_SMART_MODE_ACTIVE, true)
            .putString(KEY_NORMAL_SITE_NAME, normal.name)
            .putString(KEY_NORMAL_SITE_SERVER, normal.server)
            .putString(KEY_SITE_NAME, recommended.name)
            .putString(KEY_SITE_SERVER, recommended.server)
            .apply()
    }

    override fun loadSmartHistory(): Map<String, SmartHealthRecord> =
        prefs.getStringSet(KEY_SMART_HISTORY_SITES, emptySet()).orEmpty().associateWith(::loadHealthRecord)

    override fun recordSmartResult(site: String, metrics: SmartSelectionPolicy.Metrics, success: Boolean) {
        val previous = loadHealthRecord(site)
        val now = System.currentTimeMillis()
        val next = if (success) {
            previous.copy(
                successes = previous.successes + 1,
                consecutiveFailures = 0,
                lastSuccessAtMs = now,
                medianMs = metrics.medianMs,
            )
        } else {
            previous.copy(
                failures = previous.failures + 1,
                consecutiveFailures = previous.consecutiveFailures + 1,
                lastFailureAtMs = now,
            )
        }
        val key = healthKey(site)
        prefs.edit()
            .putStringSet(KEY_SMART_HISTORY_SITES, prefs.getStringSet(KEY_SMART_HISTORY_SITES, emptySet()).orEmpty() + site)
            .putInt("${key}_successes", next.successes)
            .putInt("${key}_failures", next.failures)
            .putInt("${key}_consecutive", next.consecutiveFailures)
            .putLong("${key}_last_success", next.lastSuccessAtMs)
            .putLong("${key}_last_failure", next.lastFailureAtMs)
            .putLong("${key}_median", next.medianMs)
            .apply()
    }

    private fun loadHealthRecord(site: String): SmartHealthRecord {
        val key = healthKey(site)
        return SmartHealthRecord(
            successes = prefs.getInt("${key}_successes", 0),
            failures = prefs.getInt("${key}_failures", 0),
            consecutiveFailures = prefs.getInt("${key}_consecutive", 0),
            lastSuccessAtMs = prefs.getLong("${key}_last_success", 0L),
            lastFailureAtMs = prefs.getLong("${key}_last_failure", 0L),
            medianMs = prefs.getLong("${key}_median", 0L),
        )
    }

    private fun string(key: String): String = prefs.getString(key, "").orEmpty()

    private fun siteOrNull(nameKey: String, serverKey: String): VpnSite? {
        val site = VpnSite(string(nameKey), string(serverKey))
        return site.takeIf { it.name.isNotBlank() && it.server.isNotBlank() }
    }

    private fun rulesKey(mode: ConnectionMode): String = when (mode) {
        ConnectionMode.DOMESTIC_DIRECT -> KEY_DOMESTIC_DIRECT_RULES
        ConnectionMode.FOREIGN_DIRECT -> KEY_FOREIGN_DIRECT_RULES
    }

    private fun healthKey(site: String): String = "smart_health_${Integer.toHexString(site.hashCode())}"

    companion object {
        private const val PREFS_NAME = "anyconnect_mobile_settings"

        private const val KEY_USERNAME = "username"
        private const val KEY_PASSWORD = "password"
        private const val KEY_SITE_NAME = "site_name"
        private const val KEY_SITE_SERVER = "site_server"
        private const val KEY_MODE = "mode"
        private const val KEY_DOMESTIC_DIRECT_RULES = "domestic_direct_rules"
        private const val KEY_FOREIGN_DIRECT_RULES = "foreign_direct_rules"
        private const val KEY_LAST_MESSAGE = "last_message"
        private const val KEY_SMART_MODE_ACTIVE = "smart_mode_active"
        private const val KEY_NORMAL_SITE_NAME = "normal_site_name"
        private const val KEY_NORMAL_SITE_SERVER = "normal_site_server"
        private const val KEY_SMART_TX_PENDING = "smart_tx_pending"
        private const val KEY_SMART_TX_SITE_NAME = "smart_tx_site_name"
        private const val KEY_SMART_TX_SITE_SERVER = "smart_tx_site_server"
        private const val KEY_SMART_TX_MODE = "smart_tx_mode"
        private const val KEY_SMART_HISTORY_SITES = "smart_history_sites"
    }
}

data class SmartSelectionTransaction(
    val originalSite: VpnSite,
    val originalMode: ConnectionMode,
)
