"""从 Playwright trace.network 提取 /api/editor/article/submit 的响应体(找 sha1 → 读 resources)。"""
import glob
import json
import os
import sys

trace_dir = sys.argv[1] if len(sys.argv) > 1 else "."


def find_sha(obj, want):
    """递归找含 want(url 子串)的节点里的 response content _sha1。"""
    hits = []

    def walk(o):
        if isinstance(o, dict):
            url = o.get("url", "")
            if isinstance(url, str) and want in url:
                resp = o.get("response", {}) or {}
                content = (resp.get("content") or {}) if isinstance(resp, dict) else {}
                sha = content.get("_sha1") or content.get("sha1")
                if sha:
                    hits.append((o.get("status") or (resp.get("status") if isinstance(resp, dict) else None), sha, content.get("mimeType")))
            for v in o.values():
                walk(v)
        elif isinstance(o, list):
            for v in o:
                walk(v)

    walk(obj)
    return hits


for nf in glob.glob(os.path.join(trace_dir, "*.network")):
    for line in open(nf, encoding="utf-8", errors="replace"):
        if "article/submit" not in line:
            continue
        try:
            o = json.loads(line)
        except Exception:
            continue
        for status, sha, mime in find_sha(o, "article/submit"):
            print("status", status, "sha", sha, "mime", mime)
            rp = os.path.join(trace_dir, "resources", sha)
            for cand in (rp, rp + ".dat", rp + ".json"):
                if os.path.exists(cand):
                    body = open(cand, encoding="utf-8", errors="replace").read()
                    print("BODY:", body[:500])
                    break
