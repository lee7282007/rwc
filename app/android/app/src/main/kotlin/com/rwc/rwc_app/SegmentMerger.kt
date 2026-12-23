package com.rwc.rwc_app

import android.media.MediaCodec
import android.media.MediaExtractor
import android.media.MediaFormat
import android.media.MediaMuxer
import java.io.File
import java.nio.ByteBuffer

/**
 * Joins a meeting's recording segments into one m4a, the Android twin of
 * RecordingMerger.swift.
 *
 * The AAC samples are copied as they are, with each segment's timestamps
 * shifted to follow the one before, so a two-hour meeting joins in seconds.
 * A segment that can't be read — the last one after a crash, never finished
 * — is skipped, and one that breaks off part way keeps what was read.
 *
 * Returns the same map the Dart side reads from iOS:
 * {ok, durationMs, used, error}.
 */
object SegmentMerger {
    fun merge(segments: List<String>, out: String): Map<String, Any> {
        File(out).delete()
        var muxer: MediaMuxer? = null
        var track = -1
        var offsetUs = 0L
        var used = 0
        val buffer = ByteBuffer.allocate(1 shl 20)
        val info = MediaCodec.BufferInfo()

        try {
            for (path in segments) {
                val extractor = MediaExtractor()
                var wrote = 0
                var lastPtsUs = offsetUs
                var frameUs = DEFAULT_FRAME_US
                try {
                    extractor.setDataSource(path)
                    val index = (0 until extractor.trackCount).firstOrNull {
                        extractor.getTrackFormat(it).getString(MediaFormat.KEY_MIME)?.startsWith("audio/") == true
                    } ?: continue
                    extractor.selectTrack(index)
                    val format = extractor.getTrackFormat(index)
                    if (format.containsKey(MediaFormat.KEY_SAMPLE_RATE)) {
                        frameUs = AAC_FRAME_SAMPLES * 1_000_000L / format.getInteger(MediaFormat.KEY_SAMPLE_RATE)
                    }
                    val m = muxer ?: MediaMuxer(out, MediaMuxer.OutputFormat.MUXER_OUTPUT_MPEG_4).also {
                        track = it.addTrack(format)
                        it.start()
                        muxer = it
                    }
                    while (true) {
                        buffer.clear()
                        val size = extractor.readSampleData(buffer, 0)
                        if (size < 0) break
                        info.offset = 0
                        info.size = size
                        info.presentationTimeUs = offsetUs + extractor.sampleTime
                        info.flags = if (extractor.sampleFlags and MediaExtractor.SAMPLE_FLAG_SYNC != 0) {
                            MediaCodec.BUFFER_FLAG_KEY_FRAME
                        } else {
                            0
                        }
                        m.writeSampleData(track, buffer, info)
                        lastPtsUs = info.presentationTimeUs
                        wrote++
                        extractor.advance()
                    }
                } catch (e: Exception) {
                    // Unreadable or cut short: keep whatever was written.
                } finally {
                    extractor.release()
                }
                if (wrote > 0) {
                    offsetUs = lastPtsUs + frameUs
                    used++
                }
            }
            if (used == 0) {
                return mapOf("ok" to false, "durationMs" to 0, "used" to 0, "error" to "no readable segments")
            }
            muxer?.stop()
        } catch (e: Exception) {
            return mapOf("ok" to false, "durationMs" to 0, "used" to used, "error" to (e.message ?: "merge failed"))
        } finally {
            try {
                muxer?.release()
            } catch (_: Exception) {
            }
        }
        return mapOf("ok" to true, "durationMs" to offsetUs / 1000, "used" to used, "error" to "")
    }

    private const val AAC_FRAME_SAMPLES = 1024L
    private const val DEFAULT_FRAME_US = 23_220L
}
