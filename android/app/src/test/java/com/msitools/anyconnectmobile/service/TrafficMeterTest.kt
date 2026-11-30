package com.msitools.anyconnectmobile.service

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class TrafficMeterTest {
    private val meter = TrafficMeter()

    @Test
    fun firstSampleIsOnlyABaseline() {
        assertNull(meter.sample(nowMs = 10_000L, rxBytes = 5_000_000L, txBytes = 1_000_000L))
        assertEquals(2_000L to 500L, meter.sample(nowMs = 11_000L, rxBytes = 5_002_000L, txBytes = 1_000_500L))
    }

    /** 后台停采一小时再回来，不能把这一小时的流量摊成一个“实时”速率。 */
    @Test
    fun longPauseStartsANewBaseline() {
        meter.sample(10_000L, 0L, 0L)
        assertNull(meter.sample(3_610_000L, 900_000_000L, 0L))
        assertEquals(1_000L to 0L, meter.sample(3_611_000L, 900_001_000L, 0L))
    }

    @Test
    fun countersRestartingFromZeroNeverProduceNegativeRates() {
        meter.sample(10_000L, 9_000L, 9_000L)
        assertEquals(0L to 0L, meter.sample(11_000L, 100L, 50L))
    }
}
