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

/**
 * 门店实景无人直播安卓助手主界面：
 * 输入后台生成的配对参数 → 拉取完整场景语音包（含循环话术组与商品讲解组）→ 开启无障碍弹幕监听 → 一键播报与实时回执。
 */
class MainActivity : AppCompatActivity() {

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private val mainHandler = Handler(Looper.getMainLooper())
    private var liveClient: LaikeLiveClient? = null
    private lateinit var controller: VoiceBroadcastController
    private lateinit var logView: TextView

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

        val connectBtn = Button(this).apply { text = "1. 连接场景并拉取语音包" }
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
            player = AndroidMediaPlayerAdapter(::appendLog),
            scheduleDelay = { delayMs, action -> mainHandler.postDelayed(action, delayMs) },
            onPlaybackStateChange = { state, clipId ->
                liveClient?.sendPlaybackState(state, clipId)
            },
            onLog = ::appendLog,
        )

        accessibilityBtn.setOnClickListener {
            startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))
        }

        connectBtn.setOnClickListener {
            val baseUrl = serverInput.text.toString().trim()
            val sceneId = sceneInput.text.toString().trim().toIntOrNull() ?: 1
            val token = tokenInput.text.toString().trim()
            scope.launch {
                try {
                    val client = LaikeLiveClient(baseUrl, sceneId, token)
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
                        onControl = { action ->
                            runOnUiThread {
                                when (action) {
                                    "pause" -> controller.pause()
                                    "resume" -> controller.resume()
                                    "next" -> controller.skipCurrent()
                                    "stop" -> stopBroadcastAndDetatchDanmaku()
                                }
                            }
                        },
                        onStatus = { msg -> runOnUiThread { appendLog(msg) } },
                    )
                    LiveDanmakuAccessibilityService.onDanmakuCaptured = { nick, content ->
                        if (controller.running) {
                            runOnUiThread { appendLog("捕获评论 [$nick]: $content") }
                            client.sendComment(nick, content)
                        }
                    }
                    appendLog("场景「${bundle.sceneName}」已就绪（共 ${bundle.allGroups.size} 组 / ${bundle.totalClipCount} 条语音，组间隔 ${bundle.groupIntervalSec}s）")
                } catch (e: Exception) {
                    appendLog("连接失败：${e.message}")
                }
            }
        }

        startBtn.setOnClickListener { controller.start() }
        pauseBtn.setOnClickListener {
            if (controller.paused) controller.resume() else controller.pause()
        }
        skipBtn.setOnClickListener { controller.skipCurrent() }
        stopBtn.setOnClickListener { stopBroadcastAndDetatchDanmaku() }
    }

    private fun stopBroadcastAndDetatchDanmaku() {
        controller.stop()
        LiveDanmakuAccessibilityService.onDanmakuCaptured = null
    }

    private fun appendLog(msg: String) {
        logView.append("• $msg\n")
    }

    override fun onDestroy() {
        super.onDestroy()
        stopBroadcastAndDetatchDanmaku()
        liveClient?.disconnect()
        scope.cancel()
    }
}

private class AndroidMediaPlayerAdapter(
    private val onLog: (String) -> Unit,
) : AudioPlayerAdapter {
    private var mediaPlayer: MediaPlayer? = null
    private var activeCallback: ((Boolean) -> Unit)? = null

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
                setDataSource(item.audioUrl)
                setOnPreparedListener { start() }
                setOnCompletionListener {
                    val cb = activeCallback
                    activeCallback = null
                    releasePlayer()
                    cb?.invoke(true)
                }
                setOnErrorListener { _, what, extra ->
                    onLog("音频播放失败($what/$extra): ${item.audioUrl}")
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
            onLog("加载音频异常: ${e.message}")
            val cb = activeCallback
            activeCallback = null
            cb?.invoke(false)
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
