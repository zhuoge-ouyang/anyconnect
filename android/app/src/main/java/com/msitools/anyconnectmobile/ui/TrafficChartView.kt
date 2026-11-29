package com.msitools.anyconnectmobile.ui

import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.os.SystemClock
import android.util.AttributeSet
import android.view.View
import kotlin.math.max

class TrafficChartView @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0,
) : View(context, attrs, defStyleAttr) {
    private data class Sample(val second: Long, val rxBps: Long, val txBps: Long)

    private val samples = ArrayDeque<Sample>(60)
    private val downloadPaint = linePaint("#0D87A1")
    private val uploadPaint = linePaint("#89BEB0")
    private val baselinePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.parseColor("#DCE5DF")
        strokeWidth = dp(1f)
    }
    private val chartPath = Path()

    init {
        contentDescription = "最近 60 秒实测下载和上传速率，暂无数据"
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_YES
    }

    fun record(rxBps: Long, txBps: Long) {
        val second = SystemClock.elapsedRealtime() / 1_000L
        val sample = Sample(second, rxBps.coerceAtLeast(0L), txBps.coerceAtLeast(0L))
        if (samples.lastOrNull()?.second == second) {
            samples.removeLast()
        }
        samples.addLast(sample)
        while (samples.firstOrNull()?.let { it.second < second - 59L } == true) {
            samples.removeFirst()
        }
        while (samples.size > 60) {
            samples.removeFirst()
        }
        contentDescription = "最近 60 秒实测下载和上传速率，共 ${samples.size} 个采样点"
        invalidate()
    }

    fun reset() {
        samples.clear()
        contentDescription = "最近 60 秒实测下载和上传速率，暂无数据"
        invalidate()
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        setMeasuredDimension(
            resolveSize(suggestedMinimumWidth, widthMeasureSpec),
            resolveSize(max(suggestedMinimumHeight, dp(88f).toInt()), heightMeasureSpec),
        )
    }

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        val left = paddingLeft.toFloat() + dp(2f)
        val right = width - paddingRight.toFloat() - dp(2f)
        val top = paddingTop.toFloat() + dp(3f)
        val bottom = height - paddingBottom.toFloat() - dp(3f)
        if (right <= left || bottom <= top) return

        canvas.drawLine(left, bottom, right, bottom, baselinePaint)
        val latestSecond = SystemClock.elapsedRealtime() / 1_000L
        val visible = samples.filter { it.second >= latestSecond - 59L }
        if (visible.isEmpty()) return

        val scale = visible.fold(1_024L) { maximum, sample ->
            max(maximum, max(sample.rxBps, sample.txBps))
        }.toDouble()
        drawSeries(canvas, visible, latestSecond, scale, left, right, top, bottom, downloadPaint) { it.rxBps }
        drawSeries(canvas, visible, latestSecond, scale, left, right, top, bottom, uploadPaint) { it.txBps }
    }

    private fun drawSeries(
        canvas: Canvas,
        visible: List<Sample>,
        latestSecond: Long,
        scale: Double,
        left: Float,
        right: Float,
        top: Float,
        bottom: Float,
        paint: Paint,
        value: (Sample) -> Long,
    ) {
        chartPath.reset()
        var previousSecond: Long? = null
        for (sample in visible) {
            val fraction = (value(sample).toDouble() / scale).coerceIn(0.0, 1.0)
            if (!fraction.isFinite()) continue
            val x = left + ((sample.second - latestSecond + 59L).toFloat() / 59f) * (right - left)
            val y = bottom - fraction.toFloat() * (bottom - top)
            if (previousSecond == null || sample.second - previousSecond > 1L) {
                chartPath.moveTo(x, y)
            } else {
                chartPath.lineTo(x, y)
            }
            canvas.drawPoint(x, y, paint)
            previousSecond = sample.second
        }
        canvas.drawPath(chartPath, paint)
    }

    private fun linePaint(hexColor: String) = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.parseColor(hexColor)
        style = Paint.Style.STROKE
        strokeWidth = dp(2f)
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }

    private fun dp(value: Float) = value * resources.displayMetrics.density
}
