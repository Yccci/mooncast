@file:Suppress("UNUSED_PARAMETER")

package com.mooncast.player.engine

import android.content.Context
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine

/** MPV is only present in the standard player variant. */
fun createMpvEngine(context: Context, config: PlayerConfig): PlayerEngine? = null
