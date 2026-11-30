package com.msitools.anyconnectmobile.core

data class RuleExpansionResult(
    val rulesText: String,
    val addedCount: Int,
)

object WhitelistRuleExpander {
    private val googleHosts = listOf(
        "google.com",
        "www.google.com",
        "accounts.google.com",
        "clients3.google.com",
        "connectivitycheck.gstatic.com",
        "gstatic.com",
        "www.gstatic.com",
        "googleapis.com",
        "www.googleapis.com",
        "googleusercontent.com",
        "lh3.googleusercontent.com",
        "googlevideo.com",
        "youtube.com",
        "www.youtube.com",
        "ytimg.com",
        "i.ytimg.com",
    )
    private val youtubeHosts = listOf(
        "youtube.com",
        "www.youtube.com",
        "m.youtube.com",
        "youtu.be",
        "ytimg.com",
        "i.ytimg.com",
        "googlevideo.com",
    )
    private val aliases = mapOf(
        "google" to googleHosts,
        "google.com" to googleHosts,
        "谷歌" to googleHosts,
        "goole" to googleHosts,
        "youtube" to youtubeHosts,
        "youtube.com" to youtubeHosts,
    )

    /** 可以直接输入的关键字，不是完整域名。 */
    internal val keywords: Set<String> = aliases.keys.filterNotTo(mutableSetOf()) { '.' in it }

    fun mergeAndExpand(existingRules: String, newRules: String): RuleExpansionResult {
        val existing = expand(existingRules)
        val merged = (existing + expand(newRules)).distinct()
        return RuleExpansionResult(
            rulesText = merged.joinToString("\n"),
            addedCount = merged.size - existing.size,
        )
    }

    fun expand(rawRules: String): List<String> =
        RouteRuleParser.parse(splitRawRules(rawRules).flatMap(::expandOne).joinToString("\n"))
            .map(::formatParsedRule)

    /** 每行一条，也接受用逗号、分号隔开；# 之后是注释。 */
    internal fun splitRawRules(rawRules: String): List<String> =
        rawRules.lineSequence()
            .flatMap { it.split(',', '，', ';', '；').asSequence() }
            .map { it.substringBefore("#").trim() }
            .filter { it.isNotEmpty() }
            .toList()

    private fun expandOne(input: String): List<String> {
        val key = input.lowercase()
            .removePrefix("https://")
            .removePrefix("http://")
            .substringBefore("/")
            .removePrefix("www.")
            .trim()
        return aliases[key] ?: listOf(input)
    }

    private fun formatParsedRule(rule: ParsedRouteRule): String =
        if (rule.prefixLength == null) rule.value else "${rule.value}/${rule.prefixLength}"
}
