package com.laike.livehelper.engine

import java.util.ArrayDeque
import java.util.Random

enum class InterruptMode {
    NATURAL_PAUSE,
    AFTER_CLIP,
    IMMEDIATE;

    companion object {
        fun fromWire(value: String?): InterruptMode = when (value?.lowercase()) {
            "immediate" -> IMMEDIATE
            "after_clip" -> AFTER_CLIP
            else -> NATURAL_PAUSE
        }
    }
}

data class AudioItem(
    val id: String,
    val title: String,
    val audioUrl: String,
    val text: String,
    val durationMs: Long = 0L,
    val isReply: Boolean = false,
)

data class AudioGroupBundle(
    val id: Int,
    val name: String,
    val playMode: String = "sequential",
    val clips: List<AudioItem> = emptyList(),
)

interface AudioPlayerAdapter {
    fun play(item: AudioItem, onCompleted: (completed: Boolean) -> Unit)
    fun stopCurrent()
    fun pauseCurrent()
    fun resumeCurrent()
}

/**
 * 实景无人直播手机端播控状态机：
 * - 支持多语音组顺序/随机播放，仅在组与组之间应用 groupIntervalSec（0 秒连续，>0 秒仅组间暂停）
 * - 区分手动跳过（正常前进下一句）与 P1 答复打断（回退游标不漏讲）
 * - 区分三种插播时机：immediate（立即打断）、natural_pause（短暂换气停顿后切入）、after_clip（播完当前句再切入）
 * - 每次播放/结束/跳过/报错/停止/去重均触发 onPlaybackStateChange 回执，确保服务端 Player 队列永不卡死
 * - stop() 后拒绝迟到答复入队并同步上报 stopped 状态
 */
class VoiceBroadcastController(
    private val player: AudioPlayerAdapter,
    private val random: Random = Random(),
    private val scheduleDelay: (delayMs: Long, action: () -> Unit) -> Unit = { _, action -> action() },
    private val onPlaybackStateChange: (state: String, clipId: String?) -> Unit = { _, _ -> },
    private val onLog: (String) -> Unit = {},
) {
    private var scriptGroups: List<AudioGroupBundle> = emptyList()
    private var playMode: String = "sequential"
    private var groupIntervalSec: Int = 0
    private var interruptMode: InterruptMode = InterruptMode.NATURAL_PAUSE

    private var groupCursor: Int = 0
    private var activeGroupIndex: Int = -1
    private val groupItemCursors: MutableMap<Int, Int> = mutableMapOf()
    private var lastGroupCompleted: Boolean = false

    private val replyQueue: ArrayDeque<AudioItem> = ArrayDeque()
    private val recentReplyKeys: LinkedHashMap<String, Long> = LinkedHashMap()

    private var pendingSkip: Boolean = false
    private var interruptedByReply: Boolean = false
    private var pendingNaturalPause: Boolean = false
    private var generation: Long = 0L

    var running: Boolean = false
        private set
    var paused: Boolean = false
        private set
    var currentItem: AudioItem? = null
        private set

    fun configureScene(
        groups: List<AudioGroupBundle>,
        playMode: String = "sequential",
        groupIntervalSec: Int = 0,
        interruptMode: InterruptMode = InterruptMode.NATURAL_PAUSE,
    ) {
        this.scriptGroups = groups.filter { it.clips.isNotEmpty() }
        this.playMode = playMode
        this.groupIntervalSec = groupIntervalSec.coerceAtLeast(0)
        this.interruptMode = interruptMode
        this.groupCursor = 0
        this.activeGroupIndex = -1
        this.groupItemCursors.clear()
        this.lastGroupCompleted = false
        val totalClips = this.scriptGroups.sumOf { it.clips.size }
        onLog("已加载直播场景：${this.scriptGroups.size} 个语音组 / $totalClips 条语音，模式=$playMode，组间隔=${this.groupIntervalSec}s，插播=$interruptMode")
    }

    fun hasPlayableAudio(): Boolean = scriptGroups.any { it.clips.isNotEmpty() }

    fun start() {
        if (running) return
        if (!hasPlayableAudio()) {
            onLog("当前场景无可播放的话术或商品语音，请先在后台补充语音组")
            return
        }
        running = true
        paused = false
        generation++
        onLog("开始实景话术播报")
        playNext()
    }

    fun pause() {
        if (!running || paused) return
        paused = true
        player.pauseCurrent()
        onPlaybackStateChange("paused", currentItem?.id)
        onLog("已暂停播报")
    }

    fun resume() {
        if (!running || !paused) return
        paused = false
        if (currentItem != null) {
            player.resumeCurrent()
            onPlaybackStateChange("playing", currentItem?.id)
            onLog("继续当前播报")
        } else {
            playNext()
        }
    }

    fun skipCurrent() {
        if (!running || currentItem == null) return
        pendingSkip = true
        interruptedByReply = false
        onLog("手动跳过当前话术：${currentItem?.title ?: "-"}")
        player.stopCurrent()
    }

    fun stop() {
        running = false
        paused = false
        pendingSkip = false
        interruptedByReply = false
        pendingNaturalPause = false
        generation++
        replyQueue.clear()
        currentItem = null
        player.stopCurrent()
        onPlaybackStateChange("stopped", null)
        onLog("已停止播报并清空待播答复队列")
    }

    /**
     * 收到后端实时答复音频后入队；未运行状态下拒绝入队，10 秒内相同文案自动去重并向服务端回报 ended 释放队列。
     */
    fun enqueueReply(item: AudioItem, nowMs: Long = System.currentTimeMillis()): Boolean {
        if (!running) {
            onLog("播报已停止，丢弃迟到答复：${item.text}")
            onPlaybackStateChange("ended", item.id)
            return false
        }
        val dedupeKey = item.text.trim()
        val lastAt = recentReplyKeys[dedupeKey]
        if (lastAt != null && nowMs - lastAt < 10_000L) {
            onLog("重复答复已去重并释放服务端队列：$dedupeKey")
            onPlaybackStateChange("ended", item.id)
            return false
        }
        recentReplyKeys[dedupeKey] = nowMs
        if (recentReplyKeys.size > 60) {
            val firstKey = recentReplyKeys.keys.firstOrNull()
            if (firstKey != null) recentReplyKeys.remove(firstKey)
        }

        val replyItem = item.copy(isReply = true)
        replyQueue.addLast(replyItem)
        onLog("收到观众答复入队（队列 ${replyQueue.size}）：${replyItem.text}")

        if (paused) return true

        val cur = currentItem
        if (cur == null) {
            playNext()
        } else if (!cur.isReply) {
            when (interruptMode) {
                InterruptMode.IMMEDIATE -> {
                    interruptedByReply = true
                    pendingSkip = false
                    player.stopCurrent()
                }
                InterruptMode.NATURAL_PAUSE -> {
                    if (!pendingNaturalPause) {
                        pendingNaturalPause = true
                        val token = generation
                        onLog("等待自然换气停顿（600ms）后切入答复")
                        scheduleDelay(600L) {
                            pendingNaturalPause = false
                            if (running && !paused && generation == token && currentItem != null && !currentItem!!.isReply) {
                                interruptedByReply = true
                                pendingSkip = false
                                player.stopCurrent()
                            }
                        }
                    }
                }
                InterruptMode.AFTER_CLIP -> {
                    onLog("等待当前句播完后插入答复")
                }
            }
        }
        return true
    }

    private fun playNext() {
        if (!running || paused) return

        if (replyQueue.isNotEmpty()) {
            val reply = replyQueue.removeFirst()
            startPlaying(reply, groupIdx = -1)
            return
        }

        if (scriptGroups.isEmpty()) {
            currentItem = null
            return
        }

        // 仅在上一组完整播完、准备切到下一组且组间隔 > 0 秒时执行组间暂停
        if (lastGroupCompleted && groupIntervalSec > 0) {
            lastGroupCompleted = false
            val token = generation
            val delayMs = groupIntervalSec * 1000L
            onLog("当前话术组已播完，组间暂停 ${groupIntervalSec} 秒")
            scheduleDelay(delayMs) {
                if (running && !paused && generation == token && currentItem == null) {
                    playNext()
                }
            }
            return
        }
        lastGroupCompleted = false

        val (gIdx, clip) = pickNextScriptClip()
        startPlaying(clip, groupIdx = gIdx)
    }

    private fun startPlaying(item: AudioItem, groupIdx: Int) {
        currentItem = item
        onPlaybackStateChange("playing", item.id)
        onLog("正在播报 [${if (item.isReply) "实时答复" else "预设话术"}] ${item.title}")
        val token = generation
        player.play(item) { completed ->
            val wasSkip = pendingSkip
            val wasReplyInterrupt = interruptedByReply
            pendingSkip = false
            interruptedByReply = false

            if (!item.isReply && !completed && wasReplyInterrupt && !wasSkip && groupIdx >= 0 && groupIdx < scriptGroups.size) {
                val grp = scriptGroups[groupIdx]
                if (grp.playMode == "sequential" && grp.clips.isNotEmpty()) {
                    val curPos = groupItemCursors[groupIdx] ?: 0
                    groupItemCursors[groupIdx] = if (curPos > 0) curPos - 1 else grp.clips.size - 1
                    activeGroupIndex = groupIdx
                    lastGroupCompleted = false
                }
            }

            currentItem = null
            if (running && generation == token) {
                onPlaybackStateChange(if (completed || wasSkip || wasReplyInterrupt) "ended" else "error", item.id)
                if (!paused) {
                    playNext()
                }
            }
        }
    }

    private fun pickNextScriptClip(): Pair<Int, AudioItem> {
        if (activeGroupIndex < 0 || activeGroupIndex >= scriptGroups.size) {
            activeGroupIndex = if (playMode == "random") {
                random.nextInt(scriptGroups.size)
            } else {
                val idx = groupCursor % scriptGroups.size
                groupCursor = (groupCursor + 1) % scriptGroups.size
                idx
            }
        }

        val gIdx = activeGroupIndex
        val grp = scriptGroups[gIdx]
        val pos = groupItemCursors[gIdx] ?: 0
        val clip = if (grp.playMode == "random") {
            grp.clips[random.nextInt(grp.clips.size)]
        } else {
            grp.clips[pos % grp.clips.size]
        }

        val nextPos = pos + 1
        if (nextPos >= grp.clips.size) {
            groupItemCursors[gIdx] = 0
            activeGroupIndex = -1
            lastGroupCompleted = true
        } else {
            groupItemCursors[gIdx] = nextPos
            lastGroupCompleted = false
        }
        return gIdx to clip
    }
}
