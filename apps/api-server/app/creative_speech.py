"""Speech-only normalization; camera timings, prices in artwork and source copy stay intact."""
import re

DIGITS = "零一二三四五六七八九"
NO_TEXT = "画面中绝对不要出现任何中英文文字、招牌字、价格数字、字幕或水印，保持画面纯净无字"


def _integer(value):
    number = int(value)
    if number < 10:
        return DIGITS[number]
    for unit, label in ((100000000, "亿"), (10000, "万"), (1000, "千"), (100, "百"), (10, "十")):
        if number >= unit:
            left, right = divmod(number, unit)
            prefix = "" if unit == 10 and left == 1 else _integer(str(left))
            tail = ("一" if 10 <= right < 20 else "") + _integer(str(right)) if right else ""
            return prefix + label + (("零" if right < unit // 10 else "") + tail if right else "")


def _number(value):
    whole, dot, fraction = value.partition(".")
    spoken = "".join(DIGITS[int(c)] for c in whole) if len(whole) > 12 or (len(whole) > 1 and whole.startswith("0")) else _integer(whole)
    return spoken + ("点" + "".join(DIGITS[int(c)] for c in fraction) if dot else "")


def preprocess_spoken_text(text):
    text = re.sub(r'(?<=\d)\s+(?=[元块角分折人个份杯位件套张瓶碗])', '', str(text))
    text = re.sub(r"(\d+(?:\.\d+)?)\s*[%％]", lambda m: "百分之" + ("百" if m[1] == "100" else _number(m[1])), str(text))
    text = re.sub(r"(?<![\d.])2\s*(?=[人个份杯位件套张瓶碗])", "两", text)
    text = re.sub(r"\d+(?:\.\d+)?", lambda m: _number(m[0]), text)
    # Existing punctuation is the primary pause. Prefer clause boundaries in long stretches.
    def split(match):
        value, chunks = match[0], []
        while len(value) > 12:
            cuts = [i for i in range(6, min(13, len(value) - 5))
                    if value[i] in "，和与再让给还更每现为也" or value[i - 1] in "元人份杯套"]
            cut = cuts[-1] if cuts else min(12, len(value) - 6)
            chunks.append(value[:cut])
            value = value[cut:]
        return "，".join([*chunks, value])
    return re.sub(r"[^，。！？；、,.!?;\n]+", split, text)


def normalize_dialogue(prompt):
    # Only dialogue after an explicit speech cue, never numeric shot timestamps.
    def spoken(value):
        match = re.fullmatch(r'(<d>\[Chinese\])(.*?)(</d>)', value)
        return match[1] + preprocess_spoken_text(match[2]) + match[3] if match else preprocess_spoken_text(value)
    result = re.sub(r'((?:说|口播|台词)[：:]?[“"])([^”"\n]+)([”"])',
                    lambda m: m[1] + spoken(m[2]) + m[3], prompt)
    return re.sub(r'((?:口播|台词)[：:])([^“"\n][^\n]*)', lambda m: m[1] + spoken(m[2]), result)


def commercial_video_prompt(prompt):
    result = normalize_dialogue(prompt)
    directions = (
        "主体与动作：围绕真实商品，人物用双手拿起、展示细节再轻放，保持主体一致。\n"
        "景别与运镜：从中景缓慢向前推进至近景，细节特写从左向右横移，结束拉回中景。\n"
        "商业光影：柔和侧光与自然补光，真实材质、干净层次，避免过曝与塑料质感。\n"
        "环境声与口播：保留真实环境声与动作声；标准普通话、咬字清晰、语速舒缓自然，按短句自然停顿。\n"
        + NO_TEXT + "。"
    )
    return result if NO_TEXT in result and "标准普通话、咬字清晰、语速舒缓自然" in result else result + "\n" + directions
