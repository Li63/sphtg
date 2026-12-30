package com.laike.livehelper.service

import android.accessibilityservice.AccessibilityService
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo

/**
 * 多平台直播间公屏弹幕监听无障碍服务（抖音 / 快手 / 视频号）：
 * - 隐私安全守卫：仅当识别到当前活动窗口处于直播间界面时才采集弹幕，
 *   微信私聊会话/聊天列表窗口一律静默跳过，防止泄露私人消息。
 * - 维护滑动去重窗口，过滤历史刷屏与系统提示，提取「昵称：评论内容」结构。
 */
class LiveDanmakuAccessibilityService : AccessibilityService() {

    companion object {
        @Volatile
        var onDanmakuCaptured: ((nickname: String, content: String) -> Unit)? = null

        @Volatile
        var captureActive: Boolean = false

        private val LIVE_ROOM_MARKERS = listOf(
            "说点什么", "发弹幕", "小黄车", "直播间", "本场点赞", "小时榜", "送礼物", "连麦", "观众"
        )
        private val PRIVATE_CHAT_MARKERS = listOf(
            "按住 说话", "发送位置", "语音通话", "视频通话", "通讯录", "发现", "朋友圈"
        )
    }

    private val seenLines = LinkedHashSet<String>()
    private var baselineInitialized = false

    fun resetBaseline() {
        seenLines.clear()
        baselineInitialized = false
    }

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {
        if (!captureActive || onDanmakuCaptured == null) return
        val root = rootInActiveWindow ?: return
        val pkg = root.packageName?.toString().orEmpty()
        val className = event?.className?.toString().orEmpty()
        val extracted = mutableListOf<String>()
        collectTextNodes(root, extracted)

        // 隐私守卫：未检测到直播间界面特征（或命中私聊/聊天列表特征）时严禁采集上传
        if (!isLiveRoomWindow(pkg, className, extracted)) {
            return
        }

        if (!baselineInitialized) {
            seenLines.addAll(extracted)
            baselineInitialized = true
            return
        }

        for (line in extracted) {
            if (seenLines.contains(line)) continue
            seenLines.add(line)
            if (seenLines.size > 400) {
                val iter = seenLines.iterator()
                repeat(100) {
                    if (iter.hasNext()) {
                        iter.next()
                        iter.remove()
                    }
                }
            }
            val parsed = parseCommentLine(line) ?: continue
            onDanmakuCaptured?.invoke(parsed.first, parsed.second)
        }
    }

    override fun onInterrupt() {
        // no-op
    }

    private fun isLiveRoomWindow(pkg: String, className: String, texts: List<String>): Boolean {
        val joined = texts.joinToString(" ")
        if (PRIVATE_CHAT_MARKERS.any { joined.contains(it) }) {
            return false
        }
        if (pkg == "com.tencent.mm") {
            // 微信必须同时命中 FinderLive 窗口名或明确直播间控件文案，绝不读取普通聊天窗口
            val isFinderLive = className.contains("FinderLive", ignoreCase = true) ||
                className.contains("LiveVisitor", ignoreCase = true) ||
                className.contains("LiveAnchor", ignoreCase = true)
            val hasLiveMarkers = LIVE_ROOM_MARKERS.count { joined.contains(it) } >= 2
            return isFinderLive || hasLiveMarkers
        }
        return className.contains("Live", ignoreCase = true) || LIVE_ROOM_MARKERS.any { joined.contains(it) }
    }

    private fun collectTextNodes(node: AccessibilityNodeInfo?, out: MutableList<String>) {
        if (node == null) return
        val txt = node.text?.toString()?.trim()
        if (!txt.isNullOrEmpty() && txt.length in 3..120) {
            out.add(txt)
        }
        for (i in 0 until node.childCount) {
            collectTextNodes(node.getChild(i), out)
        }
    }

    private fun parseCommentLine(line: String): Pair<String, String>? {
        val sep = when {
            line.contains("：") -> "："
            line.contains(":") -> ":"
            else -> return null
        }
        val parts = line.split(sep, limit = 2)
        if (parts.size != 2) return null
        val nick = parts[0].trim()
        val content = parts[1].trim()
        if (nick.isEmpty() || content.length < 2) return null
        if (content.contains("来了") || content.contains("点赞了") || content.contains("关注了主播")) {
            return null
        }
        return nick to content
    }
}
