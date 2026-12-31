package com.mooncast.player.danmaku

import org.junit.Assert.*
import org.junit.Test

class DanmakuBitmapQueueTest {
    private val queue = DanmakuBitmapQueue<Int> { it }
    private fun request(id: Int, live: Boolean = false) = queue.request(id, "text$id", 0, live)

    @Test fun seekRejectsLateResultEvenWhenReusingIndex() {
        request(3)
        val stale = queue.next()!!
        queue.clear()
        val current = request(3)
        queue.complete(stale, 100, 25f)
        assertNull(current.value)
        assertNull(current.width)
        assertSame(current, queue.next())
    }

    @Test fun visibleFirstAndPromotionDoesNotRenderTwice() {
        val future = request(5)
        val active = request(4, true)
        assertSame(active, queue.next())
        assertSame(future, queue.next())
        assertSame(future, request(5, true))
        queue.complete(future, 400, 123f)
        assertEquals(123f, future.width)
        assertNull(queue.next())
    }

    @Test fun skippedAndExpiredReleaseBudget() {
        val budget = queue.available
        request(0)
        queue.complete(queue.next()!!, 500, 30f)
        request(1, true)
        queue.discardSkipped(4)
        assertEquals(budget, queue.available)
        assertFalse(queue.full)
        val live = queue.next()!!
        assertEquals(1, live.index)
        queue.complete(live, 300, 30f)
        assertEquals(budget - 300, queue.available)
        queue.remove(1)
        assertEquals(budget, queue.available)
        assertNull(queue.next())
    }

    @Test fun onlyUpcomingFixedCommentsWithCapacityAreSpeculative() {
        assertFalse(shouldPrefetchBitmap(1, 0.1, 0, 12))
        assertFalse(shouldPrefetchBitmap(5, -0.1, 0, 12))
        assertFalse(shouldPrefetchBitmap(4, 1.6, 0, 12))
        assertFalse(shouldPrefetchBitmap(4, 0.1, 12, 12))
        assertTrue(shouldPrefetchBitmap(4, 1.5, 11, 12))
        assertTrue(shouldPrefetchBitmap(5, 0.1, 0, 12))
    }

    @Test fun rejectsOversizeAndIgnoresRemovedJobs() {
        val entry = queue.request(0, "test", 0, true, 120f)
        assertEquals(120f, queue.next()!!.measuredWidth)
        queue.complete(entry, queue.available + 1, 120f)
        assertNull(entry.value)
        queue.remove(0)
        queue.complete(entry, 42, 120f)
        assertNull(entry.value)
    }
}
