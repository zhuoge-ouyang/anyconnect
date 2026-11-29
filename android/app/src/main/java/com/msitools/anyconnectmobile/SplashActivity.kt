package com.msitools.anyconnectmobile

import android.app.Activity
import android.content.Intent
import android.graphics.Typeface
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView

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

    private fun createView(): FrameLayout {
        val root = FrameLayout(this).apply { setBackgroundColor(0xFFFFFEF8.toInt()) }
        val density = resources.displayMetrics.density
        val panel = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
        }
        panel.addView(ImageView(this).apply {
            setImageResource(R.drawable.bridge_vignette)
            scaleType = ImageView.ScaleType.FIT_CENTER
            importantForAccessibility = android.view.View.IMPORTANT_FOR_ACCESSIBILITY_NO
        }, LinearLayout.LayoutParams((180 * density).toInt(), (210 * density).toInt()))
        panel.addView(TextView(this).apply {
            text = getString(R.string.title)
            textSize = 25f
            typeface = Typeface.DEFAULT_BOLD
            setTextColor(0xFF0D4238.toInt())
            gravity = Gravity.CENTER
        }, matchPanel())
        panel.addView(TextView(this).apply {
            text = "连接网络，安心守护"
            textSize = 14f
            setTextColor(0xFF6D7D85.toInt())
            gravity = Gravity.CENTER
            setPadding(0, (8 * density).toInt(), 0, (10 * density).toInt())
        }, matchPanel())
        root.addView(panel, FrameLayout.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.WRAP_CONTENT,
            Gravity.CENTER,
        ))
        return root
    }

    private fun matchPanel(): LinearLayout.LayoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
    )

    companion object {
        private const val SPLASH_MS = 1700L
    }
}
