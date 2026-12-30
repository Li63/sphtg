package com.laike.livehelper.service

import android.accessibilityservice.AccessibilityService
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo

/**
 * 多平台直播间公屏弹幕监听无障碍服务（抖音 / 快手 / 视频号）：
 * - 仅监听白名单直播应用窗口内容变化
 * - 维护滑动去重窗口，过滤历史刷屏与系统提示，提取「昵称：评论内容」结构
 * - 通过回调将真实观众提问推送至已配对的直播引擎
 */
class LiveDanmakuAccessibilityService : AccessibilityService() {

    companion object {
        @Volatile
        var onDanmakuCaptured: ((nickname: String, content: String) -> Unit)? = null
    }

    private val seenLines = LinkedHashSet<String>()
    private var baselineInitialized = false

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {
        val root = rootInActiveWindow ?: return
        val extracted = mutableListOf<String>()
        collectTextNodes(root, extracted)

        if (!baselineInitialized) {
            seenLines.addAll(extracted)
            baselineInitialized = true
            return
        }

        for (line in extracted) {
            if (seenLines.contains(line)) continue
            seenLines.add(line)
            if (seenLines.size > 400) {
                val it = seenLines.iterator()
                repeat(100) { if (it.hasNext()) { it.next(); it.remove() } }
            }
            val parsed = parseCommentLine(line) ?: continue
            onDanmakuCaptured?.invoke(parsed.first, parsed.second)
        }
    }

    override fun onInterrupt() {
        // no-op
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
