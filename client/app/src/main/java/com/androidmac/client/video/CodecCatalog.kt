package com.androidmac.client.video

import android.media.MediaCodecInfo
import android.media.MediaCodecList
import android.media.MediaFormat
import com.androidmac.client.protocol.DisplayConfig
import org.json.JSONArray
import org.json.JSONObject

object CodecCatalog {
    fun mime(codec: String) = if (codec == "hevc") "video/hevc" else "video/avc"
    private fun decoders(codec: String) = MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.filter {
        !it.isEncoder && it.isHardwareAccelerated && it.supportedTypes.any { t -> t.equals(mime(codec), true) }
    }
    private fun levelName(codec: String, level: Int): String {
        val prefix = if (codec == "hevc") "HEVCMainTierLevel" else "AVCLevel"
        val name = MediaCodecInfo.CodecProfileLevel::class.java.fields.firstOrNull {
            it.name.startsWith(prefix) && it.getInt(null) == level
        }?.name?.removePrefix(prefix) ?: return "0.0"
        return when { name == "1b" -> "1.1"; name.length == 1 -> "$name.0"; else -> "${name[0]}.${name.substring(1)}" }
    }
    fun hello(): JSONArray = JSONArray().apply {
        for (codec in listOf("h264", "hevc")) {
            val all = decoders(codec)
            if (all.isEmpty()) continue
            val caps = all.map { it.getCapabilitiesForType(mime(codec)) }
            val levels = caps.flatMap { it.profileLevels.toList() }.map { levelName(codec, it.level) }
            put(JSONObject().put("codec", codec).put("maxLevel", levels.maxByOrNull { it.toDoubleOrNull() ?: 0.0 } ?: "0.0")
                .put("lowLatency", caps.any { it.isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency) }))
        }
    }
    fun choose(c: DisplayConfig): MediaCodecInfo = decoders(c.codec).firstOrNull { info ->
        val caps = info.getCapabilitiesForType(mime(c.codec))
        val profile = when (c.profile.lowercase()) {
            "baseline" -> MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline
            "main" -> if (c.codec == "hevc") MediaCodecInfo.CodecProfileLevel.HEVCProfileMain else MediaCodecInfo.CodecProfileLevel.AVCProfileMain
            "high" -> MediaCodecInfo.CodecProfileLevel.AVCProfileHigh
            else -> -1
        }
        caps.profileLevels.any { it.profile == profile && (levelName(c.codec, it.level).toDoubleOrNull() ?: 0.0) >= (c.level.toDoubleOrNull() ?: Double.MAX_VALUE) } &&
            caps.videoCapabilities.areSizeAndRateSupported(c.width, c.height, c.fps.toDouble())
    } ?: error("${c.codec} ${c.width}×${c.height} ${c.fps}fps 하드웨어 디코더가 없습니다")

    fun format(c: DisplayConfig, info: MediaCodecInfo) = MediaFormat.createVideoFormat(mime(c.codec), c.width, c.height).apply {
        setInteger(MediaFormat.KEY_PRIORITY, 0)
        setInteger(MediaFormat.KEY_FRAME_RATE, c.fps)
        setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, PacketParser.MAX_FRAGMENTS * PacketParser.MAX_PAYLOAD)
        setInteger(MediaFormat.KEY_COLOR_STANDARD, MediaFormat.COLOR_STANDARD_BT709)
        setInteger(MediaFormat.KEY_COLOR_TRANSFER, MediaFormat.COLOR_TRANSFER_SDR_VIDEO)
        setInteger(MediaFormat.KEY_COLOR_RANGE, if (c.colorRange == "full") MediaFormat.COLOR_RANGE_FULL else MediaFormat.COLOR_RANGE_LIMITED)
        if (info.getCapabilitiesForType(mime(c.codec)).isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency))
            setInteger(MediaFormat.KEY_LOW_LATENCY, 1)
    }
}
