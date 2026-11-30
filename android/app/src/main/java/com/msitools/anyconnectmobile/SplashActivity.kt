package com.msitools.anyconnectmobile

import android.app.Activity
import android.content.Intent
import android.graphics.Typeface
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView

/** 桌面图标固定指向这个页面；改名会让用户已放好的图标失效。 */
class SplashActivity : Activity() {
    private val handler = Handler(Looper.getMainLooper())

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(createView())
        handler.postDelayed({
            startActivity(Intent(this, MainActivity::class.java))
            finish()
        }, SPLASH_MS)
    }

    override fun onDestroy() {
        handler.removeCallbacksAndMessages(null)
        super.onDestroy()
    }

    private fun createView(): View {
        val density = resources.displayMetrics.density
        return LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setBackgroundColor(0xFFFFFEF8.toInt())
            addView(ImageView(context).apply {
                setImageResource(R.drawable.bridge_vignette)
                scaleType = ImageView.ScaleType.FIT_CENTER
                importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
            }, LinearLayout.LayoutParams((180 * density).toInt(), (210 * density).toInt()))
            addView(label(getString(R.string.app_name), 25f, 0xFF0D4238.toInt()).apply {
                typeface = Typeface.DEFAULT_BOLD
            }, matchWidth())
            addView(label("连接网络，安心守护", 14f, 0xFF6D7D85.toInt()).apply {
                setPadding(0, (8 * density).toInt(), 0, (10 * density).toInt())
            }, matchWidth())
        }
    }

    private fun label(value: String, size: Float, color: Int) = TextView(this).apply {
        text = value
        textSize = size
        setTextColor(color)
        gravity = Gravity.CENTER
    }

    private fun matchWidth() = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
    )

    companion object {
        private const val SPLASH_MS = 500L
    }
}
