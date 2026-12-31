"""Normalize contact lists once and export only the caller's eligible mobile numbers."""
import csv
import hashlib
import io
import re
from zipfile import ZIP_DEFLATED, ZipFile

from fastapi.responses import StreamingResponse

MOBILE = re.compile(r"1[3-9][0-9]{9}")
LANDLINE = re.compile(r"(?:(?:0[1-9][0-9]{1,2})?[0-9]{7,8}|[48]00[0-9]{7})")


def split_phones(*values):
    """Amap may emit a delimited string or empty arrays for missing fields."""
    mobiles, landlines = {}, {}
    for value in values:
        for raw in value if isinstance(value, list) else (value,):
            if not isinstance(raw, str):
                continue
            for part in re.split(r"[;；/,，、\r\n]", raw):
                number = re.sub(r"[\s()（）-]", "", part)
                number = re.sub(r"^(?:\+86|0086)", "", number)
                if MOBILE.fullmatch(number):
                    mobiles[number] = None
                elif LANDLINE.fullmatch(number):
                    landlines[number] = None
    return list(mobiles), list(landlines)


def pack_contacts(phones, pois):
    """Index the first matching shop for each mobile, even when numbers were also supplied directly."""
    numbers = dict.fromkeys(split_phones(phones)[0])
    details = {}
    for poi in pois or ():
        business = poi.get("business")
        mobiles, lines = split_phones(
            poi.get("mobiles"), poi.get("raw_tel"), poi.get("tel"), poi.get("phone"),
            business.get("tel") if isinstance(business, dict) else None)
        lines.extend(split_phones(poi.get("landlines"))[1])
        for mobile in mobiles:
            numbers[mobile] = None
            details.setdefault(mobile, {"name": str(poi.get("name") or "")[:256],
                                        "address": str(poi.get("address") or "")[:512],
                                        "landlines": ";".join(dict.fromkeys(lines))})
    return list(numbers), details


def _hash_lines(phones, algorithm):
    # The two identifiers are Tencent's upload formats, not password digests.
    for mobile in phones:
        yield (hashlib.new(algorithm, mobile.encode("ascii")).hexdigest() + "\n").encode("ascii")


def _safe_cell(value):
    return "'" + value if value.lstrip().startswith(("=", "+", "-", "@")) else value


def _csv(phones, details, name):
    output = io.StringIO()
    writer = csv.writer(output)
    writer.writerow(["商家名称", "地址", "手机号", "座机", "归属包"])
    yield output.getvalue().encode("utf-8-sig")
    for mobile in phones:
        poi = details.get(mobile, {})
        output.seek(0)
        output.truncate()
        writer.writerow([_safe_cell(poi.get("name", "")), _safe_cell(poi.get("address", "")),
                         mobile, poi.get("landlines", ""), _safe_cell(name)])
        yield output.getvalue().encode()


GUIDE = """腾讯广告 DMP 手机号人群上传指南
1. 在腾讯广告人群管理中创建自定义人群，选择文件上传。
2. 根据后台标识类型二选一，解压后上传对应的 TXT 文件。
   HASH_MOBILE_PHONE 对应 tencent_hash_mobile_md5.txt（32 位小写 MD5）
   SHA256_MOBILE_PHONE 对应 tencent_sha256_mobile.txt（64 位小写 SHA256）
3. 每行一个已哈希的大陆手机号，不含表头、区号或 BOM。请勿重复哈希。
4. 仅上传已获合法授权的号码。撤权后请重新导出并更新已上传的人群。
"""


def _archive(phones):
    blob = io.BytesIO()
    with ZipFile(blob, "w", ZIP_DEFLATED) as archive:
        for algorithm, name in (("md5", "tencent_hash_mobile_md5.txt"), ("sha256", "tencent_sha256_mobile.txt")):
            with archive.open(name, "w") as target:
                target.writelines(_hash_lines(phones, algorithm))
        archive.writestr("腾讯广告DMP上传指南.txt", GUIDE)
    blob.seek(0)
    yield from iter(lambda: blob.read(65536), b"")


def export_pack(row, phones, fmt):
    if fmt == "csv":
        content, mime, ext = _csv(phones, row.poi_details or {}, row.name), "text/csv", "csv"
    elif fmt == "tencent_zip":
        content, mime, ext = _archive(phones), "application/zip", "zip"
    else:
        content = _hash_lines(phones, "md5" if fmt == "tencent_md5" else "sha256")
        mime, ext = "text/plain", "txt"
    filename = f"laike-pack-{row.id}-{fmt}.{ext}"
    return StreamingResponse(content, media_type=mime, headers={
        "Content-Disposition": f'attachment; filename="{filename}"', "Cache-Control": "private, no-store"})
