package com.msitools.anyconnectmobile

import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.msitools.anyconnectmobile.core.ChinaIpDatabase
import com.msitools.anyconnectmobile.core.ChinaIpDatabaseStatus
import java.io.File
import java.io.IOException
import java.util.UUID
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ChinaIpDatabaseInstrumentedTest {
    private lateinit var directory: File
    private lateinit var cache: File
    private var response = VALID_APNIC.toByteArray()
    private var downloadFailure: IOException? = null
    private var clockMs = 1_790_784_000_000L

    @Before
    fun setUp() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        directory = File(context.cacheDir, "ipdb-test-${UUID.randomUUID()}")
        assertTrue(directory.mkdirs())
        cache = File(directory, "china_ip_list.txt")
    }

    @After
    fun tearDown() {
        // This unique directory contains only synthetic test data.
        directory.deleteRecursively()
    }

    @Test
    fun missingCacheHasNoStatus() {
        assertNull(database().readStatus())
    }

    @Test
    fun savesAndReloadsRealSourceCountAndTimestamp() {
        val status = database().update()

        assertEquals(ChinaIpDatabaseStatus(2, clockMs, ChinaIpDatabase.SOURCE), status)
        assertEquals(status, database().readStatus())
        assertTrue(cache.readText().contains("# saved_at_ms=$clockMs"))
    }

    @Test
    fun failedDownloadDoesNotReplaceExistingDataOrTimestamp() {
        val previous = database().update()
        val saved = cache.readBytes()
        clockMs += 60_000L
        downloadFailure = IOException("isolated download timeout")

        assertUpdateFails()

        assertArrayEquals(saved, cache.readBytes())
        assertEquals(previous, database().readStatus())
    }

    @Test
    fun invalidOrOversizedDownloadDoesNotReplaceExistingCache() {
        val previous = database().update()
        val saved = cache.readBytes()
        response = "apnic|CN|ipv4|broken|256|20110414|allocated".toByteArray()
        assertUpdateFails()
        assertArrayEquals(saved, cache.readBytes())
        response = ByteArray(ChinaIpDatabase.MAX_DATA_BYTES + 1)
        assertUpdateFails()
        assertArrayEquals(saved, cache.readBytes())
        assertEquals(previous, database().readStatus())
    }

    @Test
    fun corruptedCacheFailsExplicitly() {
        cache.writeText("# source=${ChinaIpDatabase.SOURCE}\n# saved_at_ms=$clockMs\nexample.com/24\n")

        assertCacheFails()
    }

    @Test
    fun missingOrInvalidCacheMetadataIsNotReportedAsSuccessfulDownload() {
        listOf(
            "1.0.1.0/24\n",
            "# source=https://example.invalid/data\n# saved_at_ms=$clockMs\n1.0.1.0/24\n",
            "# source=${ChinaIpDatabase.SOURCE}\n# saved_at_ms=0\n1.0.1.0/24\n",
        ).forEach { invalid ->
            cache.writeText(invalid)
            assertCacheFails()
        }
    }

    private fun assertCacheFails() {
        try {
            database().readStatus()
            fail("Corrupted cache was accepted")
        } catch (failure: IOException) {
            assertTrue(failure.message.orEmpty().contains("缓存损坏"))
        }
    }

    @Test
    fun interruptedAtomicWriteRestoresPreviousCompleteCache() {
        val previous = database().update()
        cache.copyTo(File("${cache.path}.bak"))
        cache.writeText("incomplete write")

        assertEquals(previous, database().readStatus())
    }

    private fun database() = ChinaIpDatabase(cache, {
        downloadFailure?.let { throw it }
        response
    }, { clockMs })

    private fun assertUpdateFails() {
        try {
            database().update()
            fail("Invalid update was accepted")
        } catch (_: IOException) {
            // The explicit failure is expected; the previous successful cache is checked separately.
        }
    }

    companion object {
        private val VALID_APNIC = """
            apnic|CN|ipv4|1.0.1.0|256|20110414|allocated
            apnic|CN|ipv6|2001:250::|32|20000101|allocated
        """.trimIndent()
    }
}
