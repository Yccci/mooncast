package com.mooncast.player.ui

import android.app.Activity
import android.app.Dialog
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.view.Gravity
import android.view.View
import android.view.ViewGroup.LayoutParams.*
import android.view.Window
import android.widget.*
import com.mooncast.player.R

/** One scrollable surface for touch and D-pad. TV keeps a focusable close action. */
class PlayerPanel(private val host: Activity, private val tv: Boolean, title: String) {
    private val dialog = Dialog(host)
    private val metrics = host.resources.displayMetrics
    private val side = tv || metrics.widthPixels > metrics.heightPixels
    private val body = LinearLayout(host).apply { orientation = LinearLayout.VERTICAL }
    private var row: LinearLayout? = null
    private var hasSections = false
    private var first: View? = null
    private var selected: View? = null
    private fun dp(value: Int) = (value * metrics.density + .5f).toInt()

    private fun label(value: String, size: Float, color: Int) = TextView(host).apply {
        text = value
        textSize = size
        setTextColor(host.getColor(color))
        gravity = Gravity.CENTER_VERTICAL
    }

    init {
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE)
        dialog.setCanceledOnTouchOutside(true)
        val surface = LinearLayout(host).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundResource(R.drawable.bg_sheet)
            setPadding(dp(16), dp(12), dp(16), dp(8))
        }
        val header = LinearLayout(host).apply {
            gravity = Gravity.CENTER_VERTICAL
            minimumHeight = dp(48)
        }
        header.addView(label(title, if (tv) 25f else 22f, R.color.moon_card_text).apply {
            setTypeface(typeface, android.graphics.Typeface.BOLD)
            setPadding(dp(5), 0, 0, 0)
        }, LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
        if (tv) {
            header.addView(label("×", 28f, R.color.moon_card_text).apply {
                gravity = Gravity.CENTER
                contentDescription = "关闭"
                isFocusable = true
                setBackgroundResource(R.drawable.bg_tv_player_action)
                setOnClickListener { dialog.dismiss() }
            }, dp(48), dp(48))
        }
        surface.addView(header, MATCH_PARENT, WRAP_CONTENT)
        surface.addView(ScrollView(host).apply {
            isFocusable = false
            addView(body, MATCH_PARENT, WRAP_CONTENT)
        }, LinearLayout.LayoutParams(MATCH_PARENT, 0, 1f))
        dialog.setContentView(surface)
        dialog.window?.apply {
            setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
            setGravity(if (side) Gravity.END else Gravity.BOTTOM)
            setDimAmount(.32f)
        }
    }

    fun onCancel(action: () -> Unit) {
        dialog.setOnCancelListener { action() }
    }

    fun section(title: String) {
        hasSections = true
        row?.weightSum = 1f
        row = null
        body.addView(label(title, if (tv) 17f else 15f, R.color.moon_card_accent).apply {
            setPadding(dp(5), dp(14), dp(5), dp(5))
        })
    }

    private fun View.focusablesForPanel(): View = getFocusables(View.FOCUS_FORWARD).firstOrNull() ?: this

    fun content(view: View) {
        body.addView(view, MATCH_PARENT, WRAP_CONTENT)
        first = view.focusablesForPanel()
    }

    fun item(title: String, value: String = "", active: Boolean = false, action: () -> Unit) {
        val line = row ?: LinearLayout(host).also {
            it.weightSum = 2f
            body.addView(it, MATCH_PARENT, WRAP_CONTENT)
            row = it
        }
        val tile = LinearLayout(host).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            isFocusable = true
            isSelected = active
            minimumHeight = dp(if (tv) 58 else 52)
            setPadding(dp(12), dp(9), dp(10), dp(9))
            setBackgroundResource(R.drawable.bg_tv_player_action)
            addView(label(title, if (tv) 18f else 16f, R.color.moon_card_text),
                LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
            addView(label(if (active) "✓" else value.ifEmpty { "›" },
                if (value.isEmpty()) 22f else if (tv) 16f else 14f, R.color.moon_card_muted))
            setOnClickListener {
                dialog.dismiss()
                action()
            }
        }
        if (first == null) first = tile
        if (active) selected = tile
        line.addView(tile, LinearLayout.LayoutParams(0, MATCH_PARENT, 1f).apply {
            setMargins(dp(4), dp(4), dp(4), dp(4))
        })
        if (line.childCount == 2) row = null
    }

    fun show() {
        row?.weightSum = 1f
        dialog.show()
        val width = if (side) minOf(metrics.widthPixels - dp(16), dp(if (tv) 448 else 380)) else MATCH_PARENT
        val height = if (side) MATCH_PARENT else (metrics.heightPixels * .8f).toInt()
        val compact = !hasSections && body.childCount in 1..3 && row != null
        dialog.window?.setLayout(width, if (compact) minOf(metrics.heightPixels, dp(if (tv) 310 else 284)) else height)
        if (tv) (selected ?: first)?.requestFocus()
    }
}
