#!/usr/bin/env python3
"""Generate shared byte-level test vectors for MacTab protocol v2.

Spec: docs/mactab/protocol-v2.md (sections 3.2, 4.2, 4.3, 5).
Uses only the standard library so the vectors are independent of the
Go (Mac) and Kotlin (Android) implementations.

Usage: python3 -I gen.py > vectors.json
"""

import json
import math
import struct
import sys

VERSION = 2
VIDEO_HEADER_SIZE = 36
INPUT_HEADER_SIZE = 12
PEN_SAMPLE_SIZE = 40

MSG_PEN_SAMPLES = 0x01
MSG_PEN_STATE = 0x02
MSG_INPUT_RESET = 0x04
MSG_TIME_PING = 0x10
MSG_TIME_PONG = 0x11

NAN_BITS = 0x7FC00000  # canonical quiet NaN for float32


def f32(value):
    """Pack a float32; 'NaN' maps to the canonical quiet NaN bits."""
    if value == "NaN":
        return struct.pack(">I", NAN_BITS)
    packed = struct.pack(">f", value)
    if struct.unpack(">f", packed)[0] != value:
        raise ValueError("value is not exactly representable as float32: %r" % value)
    return packed


def video_header(f):
    if f["captureTimeUs"] >= 1 << 48:
        raise ValueError("captureTimeUs must fit in 48 bits")
    return (
        struct.pack(
            ">BBBBIIIIIHHH",
            VERSION,
            f["flags"],
            f["frameType"],
            0,
            f["sessionId"],
            f["frameId"],
            f["packetSeq"],
            f["sendOffsetUs"],
            f["lastSendOffsetUs"],
            f["configId"],
            f["packetIndex"],
            f["packetCount"],
        )
        + f["captureTimeUs"].to_bytes(6, "big")
    )


def input_header(msg_type, length, session_id, config_id):
    return struct.pack(">BBHIHH", VERSION, msg_type, length, session_id, config_id, 0)


def pen_sample(s):
    return (
        struct.pack(">IIq", s["strokeId"], s["sampleSeq"], s["eventTimeUs"])
        + f32(s["x"])
        + f32(s["y"])
        + f32(s["pressure"])
        + f32(s["tilt"])
        + f32(s["orientation"])
        + struct.pack(">BBBB", s["toolType"], s["buttons"], s["flags"], 0)
    )


def pen_state(f):
    body = struct.pack(">BBBBI", f["event"], 0, 0, 0, f["stateSeq"]) + pen_sample(f["sample"])
    length = INPUT_HEADER_SIZE + len(body)
    return input_header(MSG_PEN_STATE, length, f["sessionId"], f["configId"]) + body


def pen_samples(f):
    samples = b"".join(pen_sample(s) for s in f["samples"])
    body = struct.pack(">BBBB", len(f["samples"]), 0, 0, 0) + samples
    length = INPUT_HEADER_SIZE + len(body)
    return input_header(MSG_PEN_SAMPLES, length, f["sessionId"], f["configId"]) + body


def input_reset(f):
    return input_header(MSG_INPUT_RESET, INPUT_HEADER_SIZE, f["sessionId"], f["configId"])


def time_ping(f):
    body = struct.pack(">q", f["t1"])
    return input_header(MSG_TIME_PING, INPUT_HEADER_SIZE + len(body), f["sessionId"], f["configId"]) + body


def time_pong(f):
    body = struct.pack(">qqq", f["t1"], f["t2"], f["t3"])
    return input_header(MSG_TIME_PONG, INPUT_HEADER_SIZE + len(body), f["sessionId"], f["configId"]) + body


SAMPLE_DOWN = {
    "strokeId": 3, "sampleSeq": 100, "eventTimeUs": 123456789012,
    "x": 0.25, "y": 0.75, "pressure": 0.5, "tilt": 0.5, "orientation": -1.5,
    "toolType": 1, "buttons": 0, "flags": 0x01,
}

VALID = [
    ("video_idr_first_packet", "video_header", video_header, {
        "flags": 0x03, "frameType": 0x01, "sessionId": 17, "frameId": 1,
        "packetSeq": 1, "sendOffsetUs": 0, "lastSendOffsetUs": 1500,
        "configId": 1, "packetIndex": 0, "packetCount": 12,
        "captureTimeUs": 0x123456789ABC,
    }),
    ("video_p_ref_middle_packet", "video_header", video_header, {
        "flags": 0x00, "frameType": 0x02, "sessionId": 17, "frameId": 2,
        "packetSeq": 14, "sendOffsetUs": 400, "lastSendOffsetUs": 800,
        "configId": 1, "packetIndex": 1, "packetCount": 3,
        "captureTimeUs": 0x123456791E3C,
    }),
    ("video_p_nonref_single_packet", "video_header", video_header, {
        "flags": 0x00, "frameType": 0x04, "sessionId": 17, "frameId": 3,
        "packetSeq": 16, "sendOffsetUs": 0, "lastSendOffsetUs": 0,
        "configId": 2, "packetIndex": 0, "packetCount": 1,
        "captureTimeUs": 0x12345679417C,
    }),
    ("video_max_values", "video_header", video_header, {
        "flags": 0x03, "frameType": 0x01, "sessionId": 0xFFFFFFFF, "frameId": 0xFFFFFFFF,
        "packetSeq": 0xFFFFFFFF, "sendOffsetUs": 0xFFFFFFFF, "lastSendOffsetUs": 0xFFFFFFFF,
        "configId": 0xFFFF, "packetIndex": 0xFFFE, "packetCount": 0xFFFF,
        "captureTimeUs": (1 << 48) - 1,
    }),
    ("pen_state_down", "pen_state", pen_state, {
        "sessionId": 17, "configId": 1, "event": 2, "stateSeq": 5, "sample": SAMPLE_DOWN,
    }),
    ("pen_state_up_no_tilt", "pen_state", pen_state, {
        "sessionId": 17, "configId": 1, "event": 3, "stateSeq": 6, "sample": {
            "strokeId": 3, "sampleSeq": 103, "eventTimeUs": 123456812345,
            "x": 0.5, "y": 0.5, "pressure": 0.0, "tilt": "NaN", "orientation": "NaN",
            "toolType": 1, "buttons": 0, "flags": 0x00,
        },
    }),
    ("pen_state_proximity_in_eraser_button", "pen_state", pen_state, {
        "sessionId": 17, "configId": 1, "event": 1, "stateSeq": 1, "sample": {
            "strokeId": 0, "sampleSeq": 1, "eventTimeUs": 1000,
            "x": 0.0, "y": 1.0, "pressure": 0.0, "tilt": 0.0, "orientation": 0.0,
            "toolType": 2, "buttons": 0x01, "flags": 0x00,
        },
    }),
    ("pen_samples_two_contact_one_historical", "pen_samples", pen_samples, {
        "sessionId": 17, "configId": 1, "samples": [
            {"strokeId": 3, "sampleSeq": 101, "eventTimeUs": 123456793178,
             "x": 0.3125, "y": 0.6875, "pressure": 0.625, "tilt": 0.5, "orientation": -1.5,
             "toolType": 1, "buttons": 0, "flags": 0x03},
            {"strokeId": 3, "sampleSeq": 102, "eventTimeUs": 123456797345,
             "x": 0.375, "y": 0.625, "pressure": 0.75, "tilt": 0.5, "orientation": -1.5,
             "toolType": 1, "buttons": 0, "flags": 0x01},
        ],
    }),
    ("pen_samples_hover", "pen_samples", pen_samples, {
        "sessionId": 17, "configId": 1, "samples": [
            {"strokeId": 3, "sampleSeq": 104, "eventTimeUs": 123456820000,
             "x": 0.5, "y": 0.5, "pressure": 0.0, "tilt": 0.25, "orientation": 1.0,
             "toolType": 1, "buttons": 0, "flags": 0x00},
        ],
    }),
    ("input_reset", "input_reset", input_reset, {"sessionId": 17, "configId": 1}),
    ("time_ping", "time_ping", time_ping, {"sessionId": 17, "configId": 0, "t1": 5000000}),
    ("time_pong", "time_pong", time_pong, {
        "sessionId": 17, "configId": 0, "t1": 5000000, "t2": 987654321000, "t3": 987654321050,
    }),
]


def invalid_vectors():
    down = bytearray(pen_state({"sessionId": 17, "configId": 1, "event": 2, "stateSeq": 5,
                                "sample": SAMPLE_DOWN}))
    wrong_version = bytearray(down)
    wrong_version[0] = 1
    wrong_length = bytearray(down)
    struct.pack_into(">H", wrong_length, 2, 59)
    truncated = bytes(down[:59])
    samples_bad_count = bytearray(pen_samples({"sessionId": 17, "configId": 1,
                                               "samples": [SAMPLE_DOWN]}))
    samples_bad_count[12] = 2  # count says 2 but only one sample follows
    samples_zero = bytearray(input_header(MSG_PEN_SAMPLES, 16, 17, 1) + b"\x00\x00\x00\x00")
    unknown_type = bytearray(input_header(0x7F, 12, 17, 1))
    vid = video_header(VALID[0][3])
    video_wrong_version = bytearray(vid)
    video_wrong_version[0] = 1
    video_index_out_of_range = bytearray(video_header(dict(VALID[1][3], packetIndex=3)))
    return [
        ("input_wrong_version", "input", wrong_version, "version is not 2"),
        ("input_length_mismatch", "input", wrong_length, "length field differs from message size"),
        ("input_truncated", "input", truncated, "shorter than length field"),
        ("pen_samples_count_mismatch", "input", samples_bad_count, "count * 40 + 16 differs from length"),
        ("pen_samples_zero_count", "input", samples_zero, "count must be at least 1"),
        ("input_unknown_type", "input", unknown_type, "unknown msgType"),
        ("video_wrong_version", "video_header", video_wrong_version, "version is not 2"),
        ("video_too_short", "video_header", vid[:35], "shorter than 36 bytes"),
        ("video_packet_index_out_of_range", "video_header", video_index_out_of_range,
         "packetIndex must be less than packetCount"),
    ]


def jsonable(value):
    if isinstance(value, float) and math.isnan(value):
        return "NaN"
    if isinstance(value, dict):
        return {k: jsonable(v) for k, v in value.items()}
    if isinstance(value, list):
        return [jsonable(v) for v in value]
    return value


def main():
    out = {
        "spec": "docs/mactab/protocol-v2.md",
        "notes": [
            "All integers and float32 values are big-endian.",
            "Float fields use exactly representable float32 values; \"NaN\" means bits 0x7FC00000.",
            "video_header vectors contain only the 36-byte header (no payload).",
            "Decoders must reject every entry in 'invalid'.",
        ],
        "valid": [],
        "invalid": [],
    }
    for name, kind, fn, fields in VALID:
        data = fn(fields)
        out["valid"].append({"name": name, "kind": kind, "fields": jsonable(fields),
                             "size": len(data), "hex": data.hex()})
    for name, kind, data, reason in invalid_vectors():
        out["invalid"].append({"name": name, "kind": kind, "reason": reason, "hex": bytes(data).hex()})
    json.dump(out, sys.stdout, indent=2, ensure_ascii=False)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
