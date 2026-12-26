package com.mooncast.player.ui

/** 同一次按键序列只保留最后的目标。结束后重复抬键或过期超时都不会再次提交。 */
internal class TvSeekPreview {
    var target: Long? = null
        private set
    private var lastEventMs = 0L

    fun advance(position: Long, duration: Long, delta: Long, repeats: Int, eventMs: Long): Long? {
        if (repeats > 0 && target != null && eventMs - lastEventMs < 100L) return null
        lastEventMs = eventMs
        val step = if (repeats >= 8) delta * 3 else delta
        val limit = if (duration > 0L) duration else Long.MAX_VALUE
        val next = ((target ?: position) + step).coerceIn(0L, limit)
        target = next
        return next
    }

    fun finish(commit: Boolean): Long? {
        val value = target
        target = null
        return if (commit) value else null
    }
}
