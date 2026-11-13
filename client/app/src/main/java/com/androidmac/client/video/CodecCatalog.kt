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
    }.sortedByDescending { it.name.contains("low_latency") } // Qualcomm's low-latency variant first (stable sort)
    // HEVC decoders may report High-tier constants (HEVCHighTierLevel62); a High-tier level
    // includes the Main-tier stream of the same level, which is what the Mac sends.
    private fun levelName(codec: String, level: Int): String {
        val prefixes = if (codec == "hevc") listOf("HEVCMainTierLevel", "HEVCHighTierLevel") else listOf("AVCLevel")
        val field = MediaCodecInfo.CodecProfileLevel::class.java.fields.firstOrNull { f ->
            prefixes.any { f.name.startsWith(it) } && f.getInt(null) == level
        } ?: return "0.0"
        val name = prefixes.fold(field.name) { n, prefix -> n.removePrefix(prefix) }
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

    fun isQualcomm(info: MediaCodecInfo) = info.name.lowercase().let { it.startsWith("c2.qti") || it.startsWith("omx.qcom") }

    /**
     * Low-latency option sets, most aggressive first; [VideoDecoder] steps down when `configure` refuses one.
     * Qualcomm only, after Moonlight (`MediaCodecHelper.setDecoderLowLatencyOptions`):
     * [TIER_FULL] adds `KEY_OPERATING_RATE = Short.MAX_VALUE` (decoder clock up) in place of `KEY_PRIORITY`,
     * which some decoders reject together with it, plus decode-order output (`picture-order`, the Mac never
     * reorders); [TIER_ORDER] keeps only the latter. [TIER_BASE] is the original set.
     */
    fun tiers(info: MediaCodecInfo) = if (isQualcomm(info)) listOf(TIER_FULL, TIER_ORDER, TIER_BASE) else listOf(TIER_BASE)
    const val TIER_BASE = 0
    const val TIER_ORDER = 1
    const val TIER_FULL = 2
    fun tierName(tier: Int) = when (tier) {
        TIER_FULL -> "operating-rate+picture-order"
        TIER_ORDER -> "picture-order"
        else -> "base"
    }

    fun format(c: DisplayConfig, info: MediaCodecInfo, tier: Int = TIER_BASE) = MediaFormat.createVideoFormat(mime(c.codec), c.width, c.height).apply {
        if (tier >= TIER_FULL) setInteger(MediaFormat.KEY_OPERATING_RATE, Short.MAX_VALUE.toInt())
        else setInteger(MediaFormat.KEY_PRIORITY, 0)
        if (tier >= TIER_ORDER) setInteger("vendor.qti-ext-dec-picture-order.enable", 1)
        setInteger(MediaFormat.KEY_FRAME_RATE, c.fps)
        setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, PacketParser.MAX_FRAGMENTS * PacketParser.MAX_PAYLOAD)
        setInteger(MediaFormat.KEY_COLOR_STANDARD, MediaFormat.COLOR_STANDARD_BT709)
        setInteger(MediaFormat.KEY_COLOR_TRANSFER, MediaFormat.COLOR_TRANSFER_SDR_VIDEO)
        setInteger(MediaFormat.KEY_COLOR_RANGE, if (c.colorRange == "full") MediaFormat.COLOR_RANGE_FULL else MediaFormat.COLOR_RANGE_LIMITED)
        if (info.getCapabilitiesForType(mime(c.codec)).isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency))
            setInteger(MediaFormat.KEY_LOW_LATENCY, 1)
        // Qualcomm: output each frame as soon as it is decoded. Other decoders ignore the key.
        setInteger("vendor.qti-ext-dec-low-latency.enable", 1)
    }
}
