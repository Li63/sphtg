package com.laike.livehelper

import com.laike.livehelper.engine.AudioGroupBundle
import com.laike.livehelper.engine.AudioItem
import com.laike.livehelper.engine.AudioPlayerAdapter
import com.laike.livehelper.engine.InterruptMode
import com.laike.livehelper.engine.VoiceBroadcastController
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

private class FakePlayer : AudioPlayerAdapter {
    val played = mutableListOf<String>()
    var fadeOutCount = 0
    private var cb: ((Boolean) -> Unit)? = null

    override fun play(item: AudioItem, onCompleted: (completed: Boolean) -> Unit) {
        played.add(item.id)
        cb = onCompleted
    }

    override fun stopCurrent() {
        val fn = cb
        cb = null
        fn?.invoke(false)
    }

    override fun fadeOutAndStop(durationMs: Long, onStopped: () -> Unit) {
        fadeOutCount++
        stopCurrent()
        onStopped()
    }

    override fun pauseCurrent() {}
    override fun resumeCurrent() {}

    fun finishCurrent() {
        val fn = cb
        cb = null
        fn?.invoke(true)
    }
}

class VoiceBroadcastControllerTest {
    private val groups = listOf(
        AudioGroupBundle(
            id = 1,
            name = "迎宾组",
            playMode = "sequential",
            clips = listOf(
                AudioItem("1", "开场1", "http://x/1.wav", "欢迎来到门窗展厅"),
                AudioItem("2", "开场2", "http://x/2.wav", "三玻两腔隔音效果"),
            ),
        ),
        AudioGroupBundle(
            id = 2,
            name = "产品组",
            playMode = "sequential",
            clips = listOf(
                AudioItem("3", "产品1", "http://x/3.wav", "断桥铝窗框介绍"),
                AudioItem("4", "产品2", "http://x/4.wav", "周六可预约量尺"),
            ),
        ),
    )

    @Test
    fun realServerHandshake_drainsReplyAThenReplyBWithoutResumingScriptInBetween() {
        val player = FakePlayer()
        val scheduled = mutableListOf<Pair<Long, () -> Unit>>()
        val states = mutableListOf<Pair<String, String?>>()
        lateinit var ctrl: VoiceBroadcastController

        // 模拟真实服务端协议：只有收到 r1 的 ended 回执后，服务端才下发 r2
        ctrl = VoiceBroadcastController(
            player = player,
            scheduleDelay = { ms, fn -> scheduled.add(ms to fn) },
            onPlaybackStateChange = { s, id ->
                states.add(s to id)
                if (s == "ended" && id == "r1") {
                    ctrl.enqueueReply(AudioItem("r2", "答复2", "http://x/r2.wav", "周六可预约免费量尺"), 3000L)
                }
            },
            replyChainWaitMs = 350L,
        )
        ctrl.configureScene(groups, "sequential", groupIntervalSec = 0, InterruptMode.AFTER_CLIP)
        ctrl.start()
        assertEquals(listOf("1"), player.played)

        // 服务端仅先下发第一条 r1
        assertTrue(ctrl.enqueueReply(AudioItem("r1", "答复1", "http://x/r1.wav", "地址在朝阳路88号"), 1000L))
        assertEquals(listOf("1"), player.played)

        // 当前句播完 -> 播 r1
        player.finishCurrent()
        assertEquals(listOf("1", "r1"), player.played)

        // r1 播完 -> 上报 ended(r1) -> 服务端立刻推来 r2 -> 无缝连播 r2，中间绝不插播预设话术 2！
        player.finishCurrent()
        assertEquals(listOf("1", "r1", "r2"), player.played)

        // r2 播完 -> 进入 350ms 续答等待窗 -> 超时无新答复后恢复预设话术 2
        player.finishCurrent()
        assertEquals(listOf("1", "r1", "r2"), player.played)
        assertTrue(scheduled.any { it.first == 350L })
        scheduled.removeAt(0).second.invoke()
        assertEquals(listOf("1", "r1", "r2", "2"), player.played)
    }

    @Test
    fun naturalPauseUsesSmoothFadeOutAndSkipDoesNotRewind() {
        val player = FakePlayer()
        val ctrl = VoiceBroadcastController(
            player = player,
            replyChainWaitMs = 0L,
        )
        ctrl.configureScene(groups, "sequential", groupIntervalSec = 0, InterruptMode.NATURAL_PAUSE)
        ctrl.start()
        assertEquals(listOf("1"), player.played)

        // 手动跳过必须前进到 2
        ctrl.skipCurrent()
        assertEquals(listOf("1", "2"), player.played)

        // NATURAL_PAUSE 必须触发 fadeOutAndStop，而不是裸停；答复播完回退续播 2
        ctrl.enqueueReply(AudioItem("r1", "答复1", "http://x/r1.wav", "地址在朝阳路88号"), 1000L)
        assertEquals(1, player.fadeOutCount)
        assertEquals(listOf("1", "2", "r1"), player.played)
        player.finishCurrent()
        assertEquals(listOf("1", "2", "r1", "2"), player.played)
    }

    @Test
    fun groupIntervalOnlyPausesBetweenGroupsAndStopRejectsLateReplies() {
        val player = FakePlayer()
        val scheduled = mutableListOf<Pair<Long, () -> Unit>>()
        val states = mutableListOf<Pair<String, String?>>()
        val ctrl = VoiceBroadcastController(
            player = player,
            scheduleDelay = { ms, fn -> scheduled.add(ms to fn) },
            onPlaybackStateChange = { s, id -> states.add(s to id) },
            replyChainWaitMs = 0L,
        )
        ctrl.configureScene(groups, "sequential", groupIntervalSec = 3, InterruptMode.AFTER_CLIP)
        ctrl.start()
        player.finishCurrent()
        assertEquals(0, scheduled.size)
        player.finishCurrent()
        assertEquals(1, scheduled.size)
        assertEquals(3000L, scheduled[0].first)
        scheduled.removeAt(0).second.invoke()
        assertEquals(listOf("1", "2", "3"), player.played)

        ctrl.stop()
        assertTrue(states.contains("stopped" to null))
        assertFalse(ctrl.enqueueReply(AudioItem("r_late", "迟到答复", "http://x/late.wav", "旧问题"), 5000L))
    }
}
