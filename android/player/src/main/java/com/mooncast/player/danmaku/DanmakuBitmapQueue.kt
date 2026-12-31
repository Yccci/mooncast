package com.mooncast.player.danmaku

// Only fixed comments need an image immediately. Scrolling comments have a lead-in
// outside the right edge after admission, even when their timeline is backlogged.
internal fun shouldPrefetchBitmap(mode: Int, secondsUntil: Double, live: Int, cap: Int): Boolean =
    (mode == 4 || mode == 5) && secondsUntil > 0 && secondsUntil <= 1.5 && live < cap

/** Main-thread ownership. Only immutable job inputs go to the rasterizer. */
internal class DanmakuBitmapQueue<T>(private val byteCount: (T) -> Int) {
    class Entry<T>(
        val index: Int, val text: String, val color: Int, var visible: Boolean, val measuredWidth: Float?
    ) {
        var value: T? = null
        var width: Float? = measuredWidth
    }

    private val entries = HashMap<Int, Entry<T>>()
    private val pending = java.util.ArrayDeque<Entry<T>>()
    private var used = 0
    private var future: Entry<T>? = null
    val full get() = future != null
    val hasPending get() = pending.isNotEmpty()
    val available get() = 8 * 1024 * 1024 - used
    operator fun get(index: Int) = entries[index]

    fun request(index: Int, text: String, color: Int, visible: Boolean, width: Float? = null): Entry<T> {
        val old = entries[index]
        if (old != null) {
            if (visible && !old.visible) {
                old.visible = true
                future = null
            }
            return old
        }
        val entry = Entry<T>(index, text, color, visible, width)
        if (!visible) {
            check(future == null)
            future = entry
        }
        entries[index] = entry
        if (visible) pending.addFirst(entry) else pending.addLast(entry)
        return entry
    }

    fun next(): Entry<T>? = pending.pollFirst()

    fun complete(entry: Entry<T>, result: T?, width: Float) {
        if (entries[entry.index] !== entry) return
        entry.width = width
        if (result == null) return
        val bytes = byteCount(result)
        if (bytes > available) return
        used += bytes
        entry.value = result
    }

    fun remove(index: Int) {
        val entry = entries.remove(index) ?: return
        if (future === entry) future = null
        pending.remove(entry)
        used -= entry.value?.let(byteCount) ?: 0
    }

    fun discardSkipped(cursor: Int) {
        val entry = future ?: return
        if (entry.index < cursor) remove(entry.index)
    }

    fun clear() {
        pending.clear()
        entries.clear()
        used = 0
        future = null
    }
}
