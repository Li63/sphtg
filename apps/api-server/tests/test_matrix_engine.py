"""Core matrix invariants run without HTTP, a clock daemon, or paid services."""
from datetime import datetime, timedelta, timezone
from contextlib import closing
from pathlib import Path
import json
import subprocess

import imageio_ffmpeg

from app.media_tools import resolve_binary


BJ = timezone(timedelta(hours=8))


def test_schedule_respects_beijing_window_weekdays_and_target():
    from app.matrix_schedule import schedule

    # Wednesday in Beijing, before the first window
    at = datetime(2026, 12, 29, 23, tzinfo=timezone.utc)
    slots = schedule(at, "weekdays", [3, 5], "09:00", "21:00", None, 6, 8)
    assert [s.hour for s in slots] == [9, 11, 13, 15, 17, 19, 9, 15]
    assert all(s.tzinfo == BJ for s in slots)
    assert [s.isoweekday() for s in slots] == [3] * 6 + [5] * 2
    later = schedule(slots[5] + timedelta(hours=3), "daily", [], "09:00", "21:00", None, 2, 1)
    assert later[0] == slots[0] + timedelta(days=1)
    once = schedule(at, "once", [], None, None, slots[1], 1, 1)
    assert once == [slots[1]]


def test_assignment_preserves_scarce_platform_stock():
    from app.matrix_schedule import assign

    # Taking the first item greedily would leave the second account without a match.
    items = [{"platforms": ["douyin", "channels"]}, {"platforms": ["douyin"]}]
    platforms = ["douyin", "channels", "douyin"]
    assert assign(platforms, items, False) == [1, 0, None]
    assert assign(platforms, items, True) == [0, 0, 1]


def video_info(path):
    ffprobe = resolve_binary("ffprobe")
    if not ffprobe:
        # Keep an independent metadata oracle when the optional ffprobe is absent.
        # read_frames uses imageio's parser, not the application probe under test.
        with closing(imageio_ffmpeg.read_frames(str(path))) as reader:
            info = next(reader)
        width, height = info["source_size"]
        streams = [{"codec_name": info["codec"], "width": width, "height": height}]
        if info.get("audio_codec"):
            streams.append({"codec_name": info["audio_codec"]})
        return {"streams": streams, "format": {"duration": info["duration"]}}
    return json.loads(subprocess.check_output([
        ffprobe, "-v", "error", "-show_streams", "-show_format", "-of", "json", str(path)
    ], timeout=15))


def frame(path, time):
    return tuple(subprocess.check_output([
        resolve_binary("ffmpeg"), "-v", "error", "-ss", str(time), "-i", str(path), "-frames:v", "1",
        "-vf", "scale=1:1", "-pix_fmt", "rgb24", "-f", "rawvideo", "-"
    ], timeout=15))


def test_ffmpeg_uses_real_frames_audio_and_timing(tmp_path: Path):
    from app.matrix_media import Clip, render

    red, blue = tmp_path / "红.mp4", tmp_path / "蓝.png"
    song = tmp_path / "tone.wav"
    for path, src in [(red, "color=red:s=256x144:d=2"), (blue, "color=blue:s=256x144"),
                      (song, "sine=frequency=330:d=0.3")]:
        args = ["-frames:v", "1"] if path == blue else []
        subprocess.run([resolve_binary("ffmpeg"), "-v", "error", "-f", "lavfi", "-i", src, *args, str(path)],
                       check=True, timeout=15)
    original = red.read_bytes()
    out = tmp_path / "cut.mp4"
    out.write_bytes(render([Clip(red, "video", 400, 600), Clip(blue, "image", 0, 800)], "16:9", song))
    result = video_info(out)
    assert {s["codec_name"] for s in result["streams"]} == {"aac", "h264"}
    assert abs(float(result["format"]["duration"]) - 1.4) < 0.09
    assert frame(out, 0.15)[0] > 200
    assert frame(out, 1.1)[2] > 200
    assert red.read_bytes() == original


def test_placeholder_still_produces_a_playable_video(tmp_path):
    from app.matrix_media import Clip, render

    path = tmp_path / "sample.mp4"
    path.write_bytes(b"mock")
    out = tmp_path / "rendered.mp4"
    bgm = tmp_path / "demo.mp3"
    bgm.write_bytes(b"placeholder")
    out.write_bytes(render([Clip(path, "video", 0, 500)], "9:16", bgm))
    assert video_info(out)["streams"][0]["height"] > video_info(out)["streams"][0]["width"]
    assert len(frame(out, 0.1)) == 3
