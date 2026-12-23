package com.rwc.rwc_app

import android.content.Intent
import android.os.Build
import android.os.Handler
import android.os.Looper
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel

class MainActivity : FlutterActivity() {
    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val messenger = flutterEngine.dartExecutor.binaryMessenger

        // Meeting recording: hold the microphone in the background.
        MethodChannel(messenger, "renwocun/recording_service").setMethodCallHandler { call, result ->
            val intent = Intent(this, RecordingService::class.java)
            when (call.method) {
                "start" -> try {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                        startForegroundService(intent)
                    } else {
                        startService(intent)
                    }
                    result.success(null)
                } catch (e: Exception) {
                    result.error("start_failed", e.message, null)
                }
                "stop" -> {
                    stopService(intent)
                    result.success(null)
                }
                else -> result.notImplemented()
            }
        }

        // Meeting recording: join the segments into one file.
        MethodChannel(messenger, "renwocun/recording_merge").setMethodCallHandler { call, result ->
            if (call.method != "merge") {
                result.notImplemented()
                return@setMethodCallHandler
            }
            val segments = call.argument<List<String>>("segments")
            val out = call.argument<String>("out")
            if (segments == null || out == null) {
                result.error("invalid_args", "segments and out required", null)
                return@setMethodCallHandler
            }
            val main = Handler(Looper.getMainLooper())
            Thread {
                val merged = SegmentMerger.merge(segments, out)
                main.post { result.success(merged) }
            }.start()
        }
    }
}
