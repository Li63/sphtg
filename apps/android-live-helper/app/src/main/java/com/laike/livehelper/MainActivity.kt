package com.laike.livehelper

import android.content.Intent
import android.media.AudioAttributes
import android.media.MediaPlayer
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import com.laike.livehelper.engine.AudioItem
import com.laike.livehelper.engine.AudioPlayerAdapter
import com.laike.livehelper.engine.VoiceBroadcastController
import com.laike.livehelper.network.LaikeLiveClient
import com.laike.livehelper.service.LiveDanmakuAccessibilityService
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File

/**
 * 门店实景无人直播安卓助手主界面：
 * - 拉取语音包时自动将音频缓存至本地 cacheDir（免疫长直播签名 URL 过期）
 * - 支持 CONFIG_UPDATED 自动热刷新配置，及播报失败自动续签一次
 * - 停止播报时断开/静默旧会话并关闭无障碍采集；重新开播时自动重连 WS 并恢复弹幕回调
 * - 错误日志自动脱敏 URL 查询参数，不泄露签名凭据
 */
class MainActivity : AppCompatActivity() {

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private val mainHandler = Handler(Looper.getMainLooper())
    private var liveClient: LaikeLiveClient? = null
    private lateinit var controller: VoiceBroadcastController
    private lateinit var logView: TextView
    private var lastBaseUrl: String = ""
    private var lastSceneId: Int = 1
    private var lastToken: String = ""
    private var lastRenewAtMs: Long = 0L

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(32, 32, 32, 32)
        }

        val serverInput = EditText(this).apply {
            hint = "后端地址，如 http://192.168.1.100:8000"
            setText("http://10.0.2.2:8000")
        }
        val sceneInput = EditText(this).apply {
            hint = "场景 ID（如 1）"
            setText("1")
        }
        val tokenInput = EditText(this).apply {
            hint = "粘贴网页后台生成的 Device Token"
        }

        val connectBtn = Button(this).apply { text = "1. 连接场景并缓存语音包" }
        val accessibilityBtn = Button(this).apply { text = "2. 前往开启无障碍弹幕监听权限" }
        val startBtn = Button(this).apply { text = "▶ 开始实景播报" }
        val pauseBtn = Button(this).apply { text = "⏸ 暂停 / 继续" }
        val skipBtn = Button(this).apply { text = "⏭ 跳过当前句" }
        val stopBtn = Button(this).apply { text = "⏹ 停止播报" }

        logView = TextView(this).apply {
            textSize = 12f
            text = "来客实景直播助手就绪。请先在电脑后台「实景无人直播 → 运营中心」生成配对令牌。\n"
        }

        val scroll = ScrollView(this).apply { addView(logView) }

        listOf(serverInput, sceneInput, tokenInput, connectBtn, accessibilityBtn, startBtn, pauseBtn, skipBtn, stopBtn, scroll)
            .forEach { root.addView(it) }
        setContentView(root)

        controller = VoiceBroadcastController(
            player = AndroidMediaPlayerAdapter(mainHandler, ::appendLog),
            scheduleDelay = { delayMs, action -> mainHandler.postDelayed(action, delayMs) },
            onPlaybackStateChange = { state, clipId ->
                liveClient?.sendPlaybackState(state, clipId)
            },
            onAudioError = { item ->
                // 若签名过期导致播放失败，每 60 秒最多自动刷新一次语音包续签
                val nowMs = System.currentTimeMillis()
                if (!item.isReply && nowMs - lastRenewAtMs > 60_000L) {
                    lastRenewAtMs = nowMs
                    refreshBundleOnly("检测到预设音频播放异常，正在自动续签刷新语音包...")
                }
            },
            onLog = ::appendLog,
        )

        accessibilityBtn.setOnClickListener {
            startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))
        }

        connectBtn.setOnClickListener {
            lastBaseUrl = serverInput.text.toString().trim()
            lastSceneId = sceneInput.text.toString().trim().toIntOrNull() ?: 1
            lastToken = tokenInput.text.toString().trim()
            connectAndLoadBundle(autoStart = false)
        }

        startBtn.setOnClickListener {
            if (!controller.hasPlayableAudio()) {
                appendLog("请先点击「1. 连接场景并缓存语音包」")
                return@setOnClickListener
            }
            if (liveClient == null && lastToken.isNotBlank()) {
                connectAndLoadBundle(autoStart = true)
            } else {
                bindDanmakuChannel()
                controller.start()
            }
        }
        pauseBtn.setOnClickListener {
            if (controller.paused) controller.resume() else controller.pause()
        }
        skipBtn.setOnClickListener { controller.skipCurrent() }
        stopBtn.setOnClickListener { stopBroadcastAndDisconnect() }
    }

    private fun connectAndLoadBundle(autoStart: Boolean) {
        scope.launch {
            try {
                val client = LaikeLiveClient(lastBaseUrl, lastSceneId, lastToken, File(cacheDir, "live_audio"))
                val bundle = withContext(Dispatchers.IO) { client.fetchBundle() }
                if (bundle.totalClipCount == 0) {
                    appendLog("⚠️ 场景「${bundle.sceneName}」未包含任何可播语音（话术组 0 条、商品组 0 条），请先在网页后台配置语音后再开播")
                    return@launch
                }
                controller.configureScene(
                    groups = bundle.allGroups,
                    playMode = bundle.playMode,
                    groupIntervalSec = bundle.groupIntervalSec,
                    interruptMode = bundle.interruptMode,
                )
                liveClient?.disconnect()
                liveClient = client
                client.connectWebSocket(
                    onReplyReady = { item -> runOnUiThread { controller.enqueueReply(item) } },
                    onConfigUpdated = { runOnUiThread { refreshBundleOnly("收到后台配置变更通知，热刷新语音包...") } },
                    onControl = { action ->
                        runOnUiThread {
                            when (action) {
                                "pause" -> controller.pause()
                                "resume" -> controller.resume()
                                "next" -> controller.skipCurrent()
                                "stop" -> stopBroadcastAndDisconnect()
                            }
                        }
                    },
                    onStatus = { msg -> runOnUiThread { appendLog(msg) } },
                )
                bindDanmakuChannel()
                appendLog("场景「${bundle.sceneName}」已缓存就绪（共 ${bundle.allGroups.size} 组 / ${bundle.totalClipCount} 条语音，组间隔 ${bundle.groupIntervalSec}s）")
                if (autoStart) {
                    controller.start()
                }
            } catch (e: Exception) {
                appendLog("连接失败：${e.message}")
            }
        }
    }

    private fun refreshBundleOnly(reason: String) {
        val client = liveClient ?: return
        appendLog(reason)
        scope.launch {
            try {
                val bundle = withContext(Dispatchers.IO) { client.fetchBundle() }
                if (bundle.totalClipCount > 0) {
                    controller.configureScene(
                        groups = bundle.allGroups,
                        playMode = bundle.playMode,
                        groupIntervalSec = bundle.groupIntervalSec,
                        interruptMode = bundle.interruptMode,
                        preserveCursors = true,
                    )
                }
            } catch (e: Exception) {
                appendLog("热刷新语音包失败：${e.message}")
            }
        }
    }

    private fun bindDanmakuChannel() {
        val client = liveClient ?: return
        LiveDanmakuAccessibilityService.captureActive = true
        LiveDanmakuAccessibilityService.onDanmakuCaptured = { nick, content ->
            if (controller.running) {
                runOnUiThread { appendLog("捕获评论 [$nick]: $content") }
                client.sendComment(nick, content)
            }
        }
    }

    private fun stopBroadcastAndDisconnect() {
        LiveDanmakuAccessibilityService.captureActive = false
        LiveDanmakuAccessibilityService.onDanmakuCaptured = null
        controller.stop()
        // 主动断开旧 WS，彻底杜绝停止前产生的迟到答复在重新开播后被播报
        liveClient?.disconnect()
        liveClient = null
    }

    private fun appendLog(msg: String) {
        logView.append("• $msg\n")
    }

    override fun onDestroy() {
        super.onDestroy()
        stopBroadcastAndDisconnect()
        scope.cancel()
    }
}

private class AndroidMediaPlayerAdapter(
    private val handler: Handler,
    private val onLog: (String) -> Unit,
) : AudioPlayerAdapter {
    private var mediaPlayer: MediaPlayer? = null
    private var activeCallback: ((Boolean) -> Unit)? = null

    private fun redactUrl(url: String): String = url.substringBefore("?")

    override fun play(item: AudioItem, onCompleted: (completed: Boolean) -> Unit) {
        releasePlayer()
        activeCallback = onCompleted
        try {
            val mp = MediaPlayer().apply {
                setAudioAttributes(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_MEDIA)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                        .build(),
                )
                setVolume(1.0f, 1.0f)
                setDataSource(item.audioUrl)
                setOnPreparedListener { start() }
                setOnCompletionListener {
                    val cb = activeCallback
                    activeCallback = null
                    releasePlayer()
                    cb?.invoke(true)
                }
                setOnErrorListener { _, what, extra ->
                    onLog("音频播放失败($what/$extra): ${redactUrl(item.audioUrl)}")
                    val cb = activeCallback
                    activeCallback = null
                    releasePlayer()
                    cb?.invoke(false)
                    true
                }
                prepareAsync()
            }
            mediaPlayer = mp
        } catch (e: Exception) {
            onLog("加载音频异常: ${redactUrl(item.audioUrl)} (${e.javaClass.simpleName})")
            val cb = activeCallback
            activeCallback = null
            cb?.invoke(false)
        }
    }

    override fun fadeOutAndStop(durationMs: Long, onStopped: () -> Unit) {
        val mp = mediaPlayer
        if (mp == null) {
            stopCurrent()
            onStopped()
            return
        }
        val steps = 6
        val stepMs = (durationMs / steps).coerceAtLeast(30L)
        for (i in 1..steps) {
            handler.postDelayed({
                val vol = ((steps - i).toFloat() / steps).coerceIn(0f, 1f)
                try {
                    if (mediaPlayer === mp) {
                        mp.setVolume(vol, vol)
                    }
                } catch (_: Exception) {
                }
                if (i == steps) {
                    if (mediaPlayer === mp) {
                        stopCurrent()
                    }
                    onStopped()
                }
            }, stepMs * i)
        }
    }

    override fun stopCurrent() {
        val cb = activeCallback
        activeCallback = null
        releasePlayer()
        cb?.invoke(false)
    }

    override fun pauseCurrent() {
        mediaPlayer?.takeIf { it.isPlaying }?.pause()
    }

    override fun resumeCurrent() {
        mediaPlayer?.start()
    }

    private fun releasePlayer() {
        try {
            mediaPlayer?.stop()
        } catch (_: Exception) {
        }
        try {
            mediaPlayer?.release()
        } catch (_: Exception) {
        }
        mediaPlayer = null
    }
}
