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
                AudioItem("g1_1", "开场1", "http://x/1.wav", "欢迎来到门窗展厅"),
                AudioItem("g1_2", "开场2", "http://x/2.wav", "三玻两腔隔音效果"),
            ),
        ),
        AudioGroupBundle(
            id = 2,
            name = "产品组",
            playMode = "sequential",
            clips = listOf(
                AudioItem("g2_1", "产品1", "http://x/3.wav", "断桥铝窗框介绍"),
                AudioItem("g2_2", "产品2", "http://x/4.wav", "周六可预约量尺"),
            ),
        ),
    )

    @Test
    fun afterClipMode_reportsPlaybackStateAndDrainsSequentialReplies() {
        val player = FakePlayer()
        val states = mutableListOf<Pair<String, String?>>()
        val ctrl = VoiceBroadcastController(
            player = player,
            onPlaybackStateChange = { s, id -> states.add(s to id) },
        )
        ctrl.configureScene(groups, "sequential", groupIntervalSec = 0, InterruptMode.AFTER_CLIP)
        ctrl.start()
        assertEquals(listOf("g1_1"), player.played)

        // 连续两条提问入队，相同内容 10 秒内自动去重并回报 ended 释放服务端队列
        assertTrue(ctrl.enqueueReply(AudioItem("r1", "答复1", "http://x/r1.wav", "地址在朝阳路88号"), 1000L))
        assertFalse(ctrl.enqueueReply(AudioItem("r1_dup", "重复", "http://x/r1.wav", "地址在朝阳路88号"), 2000L))
        assertTrue(ctrl.enqueueReply(AudioItem("r2", "答复2", "http://x/r2.wav", "周六可预约免费量尺"), 3000L))
        assertTrue(states.contains("ended" to "r1_dup"))

        // AFTER_CLIP 不打断 g1_1
        assertEquals(listOf("g1_1"), player.played)
        player.finishCurrent()
        assertEquals(listOf("g1_1", "r1"), player.played)
        player.finishCurrent()
        assertTrue(states.contains("ended" to "r1"))
        assertEquals(listOf("g1_1", "r1", "r2"), player.played)
        player.finishCurrent()
        assertTrue(states.contains("ended" to "r2"))
        assertEquals(listOf("g1_1", "r1", "r2", "g1_2"), player.played)
    }

    @Test
    fun skipAdvancesWhileReplyInterruptRewindsCursor() {
        val player = FakePlayer()
        val ctrl = VoiceBroadcastController(player)
        ctrl.configureScene(groups, "sequential", groupIntervalSec = 0, InterruptMode.IMMEDIATE)
        ctrl.start()
        assertEquals(listOf("g1_1"), player.played)

        // 手动跳过 g1_1 必须前进到 g1_2，绝不回退
        ctrl.skipCurrent()
        assertEquals(listOf("g1_1", "g1_2"), player.played)

        // 答复打断 g1_2 后，答复播完应回退恢复 g1_2
        ctrl.enqueueReply(AudioItem("r1", "答复1", "http://x/r1.wav", "地址在朝阳路88号"), 1000L)
        assertEquals(listOf("g1_1", "g1_2", "r1"), player.played)
        player.finishCurrent()
        assertEquals(listOf("g1_1", "g1_2", "r1", "g1_2"), player.played)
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
        )
        ctrl.configureScene(groups, "sequential", groupIntervalSec = 3, InterruptMode.NATURAL_PAUSE)
        ctrl.start()
        assertEquals(listOf("g1_1"), player.played)

        // 组内 g1_1 -> g1_2 不应触发 3 秒暂停
        player.finishCurrent()
        assertEquals(0, scheduled.size)
        assertEquals(listOf("g1_1", "g1_2"), player.played)

        // 组 1 结束 -> 组 2 之间触发 3000ms 组间隔暂停
        player.finishCurrent()
        assertEquals(1, scheduled.size)
        assertEquals(3000L, scheduled[0].first)
        scheduled.removeAt(0).second.invoke()
        assertEquals(listOf("g1_1", "g1_2", "g2_1"), player.played)

        // NATURAL_PAUSE 收到答复先安排 600ms 换气窗，不立刻硬切
        ctrl.enqueueReply(AudioItem("r_np", "自然插播", "http://x/r.wav", "好的马上回答"), 1000L)
        assertEquals(listOf("g1_1", "g1_2", "g2_1"), player.played)
        assertEquals(600L, scheduled[0].first)

        // 停止播报后上报 stopped，并拒绝迟到答复，重新开播不会播旧答复
        ctrl.stop()
        assertTrue(states.contains("stopped" to null))
        assertFalse(ctrl.enqueueReply(AudioItem("r_late", "迟到答复", "http://x/late.wav", "旧问题"), 5000L))
        ctrl.start()
        assertFalse(player.played.contains("r_late"))
    }
}
