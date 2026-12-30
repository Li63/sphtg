package com.laike.livehelper.network

import com.laike.livehelper.engine.AudioGroupBundle
import com.laike.livehelper.engine.AudioItem
import com.laike.livehelper.engine.InterruptMode
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.util.concurrent.TimeUnit

data class SceneBundle(
    val sceneId: Int,
    val sceneName: String,
    val playMode: String,
    val groupIntervalSec: Int,
    val interruptMode: InterruptMode,
    val scriptGroups: List<AudioGroupBundle>,
    val productGroups: List<AudioGroupBundle>,
) {
    val allGroups: List<AudioGroupBundle>
        get() = if (scriptGroups.isNotEmpty()) scriptGroups + productGroups else productGroups

    val totalClipCount: Int
        get() = allGroups.sumOf { it.clips.size }
}

/**
 * 与「来客营销伴侣」一期后端对接的设备通信客户端：
 * - GET /api/v1/device/live/scenes/{sceneId}/bundle（支持将音频下载缓存到本地目录，彻底免疫长直播签名过期）
 * - WS  /ws/device/live/{sceneId}?token={deviceToken}（支持 REPLY_READY、CONFIG_UPDATED、REMOTE_CONTROL 与整型/字符串 PLAYBACK_STATE 回执）
 */
class LaikeLiveClient(
    private val baseUrl: String,
    private val sceneId: Int,
    private val deviceToken: String,
    private val cacheDir: File? = null,
) {
    private val http = OkHttpClient.Builder()
        .readTimeout(20, TimeUnit.SECONDS)
        .pingInterval(20, TimeUnit.SECONDS)
        .build()

    private var ws: WebSocket? = null

    fun fetchBundle(): SceneBundle {
        val cleanBase = baseUrl.trimEnd('/')
        val req = Request.Builder()
            .url("$cleanBase/api/v1/device/live/scenes/$sceneId/bundle")
            .header("Authorization", "Bearer $deviceToken")
            .get()
            .build()

        http.newCall(req).execute().use { resp ->
            val raw = resp.body?.string() ?: throw IllegalStateException("空响应")
            if (!resp.isSuccessful) throw IllegalStateException("拉取场景包失败 HTTP ${resp.code}")
            val env = JSONObject(raw)
            val data = env.optJSONObject("data") ?: env

            val scriptGroups = parseGroupArray(data.optJSONArray("script_groups"), cleanBase, "script")
            val productGroups = mutableListOf<AudioGroupBundle>()
            val productsArr = data.optJSONArray("products")
            if (productsArr != null) {
                for (i in 0 until productsArr.length()) {
                    val prod = productsArr.getJSONObject(i)
                    val ag = prod.optJSONObject("audio_group") ?: continue
                    val parsed = parseSingleGroup(ag, cleanBase, "product_${prod.optInt("position", i + 1)}", prod.optString("title"))
                    if (parsed.clips.isNotEmpty()) {
                        productGroups.add(parsed)
                    }
                }
            }

            return SceneBundle(
                sceneId = data.optInt("scene_id", sceneId),
                sceneName = data.optString("name", data.optString("scene_name", "实景直播场景 #$sceneId")),
                playMode = data.optString("play_mode", "sequential"),
                groupIntervalSec = data.optInt("group_interval_sec", 0),
                interruptMode = InterruptMode.fromWire(data.optString("interrupt_mode", "natural_pause")),
                scriptGroups = scriptGroups,
                productGroups = productGroups,
            )
        }
    }

    private fun downloadToCache(remoteUrl: String, clipKey: String): String {
        val dir = cacheDir ?: return remoteUrl
        return try {
            dir.mkdirs()
            val safeKey = clipKey.replace(Regex("[^a-zA-Z0-9_-]"), "_")
            val target = File(dir, "scene_${sceneId}_$safeKey.wav")
            val req = Request.Builder().url(remoteUrl).get().build()
            http.newCall(req).execute().use { resp ->
                if (resp.isSuccessful) {
                    val bytes = resp.body?.bytes()
                    if (bytes != null && bytes.isNotEmpty()) {
                        target.writeBytes(bytes)
                        return target.absolutePath
                    }
                }
            }
            remoteUrl
        } catch (_: Exception) {
            remoteUrl
        }
    }

    private fun parseGroupArray(arr: JSONArray?, cleanBase: String, prefix: String): List<AudioGroupBundle> {
        if (arr == null) return emptyList()
        val list = mutableListOf<AudioGroupBundle>()
        for (i in 0 until arr.length()) {
            val g = parseSingleGroup(arr.getJSONObject(i), cleanBase, "${prefix}_$i", null)
            if (g.clips.isNotEmpty()) list.add(g)
        }
        return list
    }

    private fun parseSingleGroup(
        obj: JSONObject,
        cleanBase: String,
        prefix: String,
        titleOverride: String?,
    ): AudioGroupBundle {
        val gid = obj.optInt("id", 0)
        val gname = titleOverride?.takeIf { it.isNotBlank() } ?: obj.optString("name", "语音组 #$gid")
        val playMode = obj.optString("play_mode", "sequential")
        val clipsArr = obj.optJSONArray("clips")
        val clips = mutableListOf<AudioItem>()
        if (clipsArr != null) {
            for (i in 0 until clipsArr.length()) {
                val c = clipsArr.getJSONObject(i)
                val audioUrl = c.optString("audio_url", "")
                if (audioUrl.isBlank()) continue
                val fullUrl = if (audioUrl.startsWith("http")) audioUrl else "$cleanBase$audioUrl"
                val clipId = c.optString("id", "${prefix}_clip_$i")
                val localOrRemote = downloadToCache(fullUrl, clipId)
                clips.add(
                    AudioItem(
                        id = clipId,
                        title = c.optString("name", "$gname #${i + 1}"),
                        audioUrl = localOrRemote,
                        text = c.optString("text", ""),
                        durationMs = c.optLong("duration_ms", 0L),
                    ),
                )
            }
        }
        return AudioGroupBundle(id = gid, name = gname, playMode = playMode, clips = clips)
    }

    fun connectWebSocket(
        onReplyReady: (AudioItem) -> Unit,
        onConfigUpdated: () -> Unit,
        onControl: (String) -> Unit,
        onStatus: (String) -> Unit,
    ) {
        disconnect()
        val cleanBase = baseUrl.trimEnd('/')
        val wsBase = cleanBase.replaceFirst("^https://".toRegex(), "wss://")
            .replaceFirst("^http://".toRegex(), "ws://")
        val req = Request.Builder()
            .url("$wsBase/ws/device/live/$sceneId?token=$deviceToken")
            .build()

        ws = http.newWebSocket(
            req,
            object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) {
                    onStatus("WebSocket 已连接至直播引擎")
                }

                override fun onMessage(webSocket: WebSocket, text: String) {
                    try {
                        val msg = JSONObject(text)
                        val type = msg.optString("type")
                        val data = msg.optJSONObject("data") ?: msg
                        when (type) {
                            "REPLY_READY" -> {
                                val audioUrl = data.optString("audio_url", "")
                                val fullUrl = if (audioUrl.startsWith("http")) audioUrl else "$cleanBase$audioUrl"
                                val modeStr = data.optString("interrupt_mode", "")
                                onReplyReady(
                                    AudioItem(
                                        id = data.optString("task_id", System.currentTimeMillis().toString()),
                                        title = data.optString("kind", "实时答复"),
                                        audioUrl = fullUrl,
                                        text = data.optString("text", ""),
                                        durationMs = data.optLong("duration_ms", 0L),
                                        isReply = true,
                                        interruptModeOverride = if (modeStr.isNotBlank()) InterruptMode.fromWire(modeStr) else null,
                                    ),
                                )
                            }
                            "CONFIG_UPDATED" -> onConfigUpdated()
                            "REMOTE_CONTROL" -> onControl(data.optString("action", ""))
                        }
                    } catch (e: Exception) {
                        onStatus("消息解析异常: ${e.message}")
                    }
                }

                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                    onStatus("WebSocket 连接断开: ${t.message}")
                }
            },
        )
    }

    fun sendComment(nickname: String, content: String) {
        val payload = JSONObject().apply {
            put("type", "COMMENT_IN")
            put("data", JSONObject().apply {
                put("nickname", nickname)
                put("content", content)
                put("ts", System.currentTimeMillis())
            })
        }
        ws?.send(payload.toString())
    }

    fun sendPlaybackState(state: String, currentClipId: String?, isReply: Boolean = false) {
        val payload = JSONObject().apply {
            put("type", "PLAYBACK_STATE")
            put("data", JSONObject().apply {
                put("state", state)
                if (currentClipId != null) {
                    val asInt = if (!isReply && !currentClipId.startsWith("0")) currentClipId.toIntOrNull() else null
                    if (asInt != null) put("current_clip_id", asInt)
                    else put("current_clip_id", currentClipId)
                }
            })
        }
        ws?.send(payload.toString())
    }

    fun disconnect() {
        ws?.close(1000, "client_stop")
        ws = null
    }
}
