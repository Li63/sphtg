"""Bounded local engines: allowlisted entry URLs and public, pinned subrequests."""
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import threading
import time
from urllib.parse import urljoin, urlsplit

import httpx

from . import ai_http, media_tools

REFERERS = {'douyin': 'https://www.douyin.com/', 'xiaohongshu': 'https://www.xiaohongshu.com/',
            'kuaishou': 'https://www.kuaishou.com/', 'bilibili': 'https://www.bilibili.com/', 'weixin': 'https://channels.weixin.qq.com/'}
DOMAINS = ('douyin.com', 'iesdouyin.com', 'snssdk.com', 'douyinvod.com', 'douyinpic.com', 'byteimg.com', 'bytedance.com',
           'ibytedtos.com', 'bytecdn.cn', 'pstatp.com', 'amemv.com', 'xiaohongshu.com', 'xhslink.com', 'xhscdn.com',
           'kuaishou.com', 'gifshow.com', 'kwaicdn.com', 'yximgs.com', 'ksapisrv.com', 'kspkg.com',
           'r.rednote.com', 'bili2233.cn', 'bili22.cn', 'bili23.cn', 'bili33.cn', 'bilibili.com', 'b23.tv', 'bilivideo.com', 'bilivideo.cn', 'hdslb.com', 'biliimg.com', 'biliapi.net',
           'channels.weixin.qq.com', 'finder.video.qq.com', 'res.wx.qq.com', 'weixin.qq.com',
           'chenzhongtech.com', 'kwimgs.com', 'kwaizt.com', 'douyincdn.com', 'douyinstatic.com',
           'zjcdn.com', 'zijieapi.com', 'bytegoofy.com', 'bytegecko.com', 'akamaized.net', 'biliapi.com', 'xhscdn.net')
FULL_DECODE_CHECK = os.getenv('LAIKE_OFFLINE') != '1'
MAX_BYTES = 200 * 1024 * 1024
BROWSER_SLOTS = threading.BoundedSemaphore(2)


def cookie_pairs(raw):
    return [(key.strip(), value.strip()) for part in raw.split(';') if '=' in part
            for key, value in [part.split('=', 1)] if key.strip() and not any(c in part for c in '\r\n\x00')]


def allow_url(url):
    if ai_http.is_share_entry(url):
        ai_http.check_url(url, media=True, share_entry=True)
    else:
        ai_http.check_url(url, media=True)
    host = (urlsplit(url).hostname or '').lower()
    if not any(host == domain or host.endswith('.' + domain) for domain in DOMAINS):
        raise ValueError('下载引擎仅支持已允许的平台公网域名')
    return url


def network_client(config, timeout=10):
    proxy = config.get('proxy_url')
    if not proxy:
        return ai_http.client(timeout)
    # The explicitly configured proxy still receives only public, pinned destinations.
    transport = ai_http.PublicTransport(proxy=proxy, trust_env=False, limits=httpx.Limits(max_keepalive_connections=0))
    return httpx.Client(timeout=timeout, transport=transport, trust_env=False, follow_redirects=False)


def browser_path():
    candidates = [
        Path('D:/Program Files/Citro Labs/ego lite/Application/ego.exe'),
        Path(os.environ.get('PROGRAMFILES', 'C:/Program Files')) / 'Citro Labs/ego lite/Application/ego.exe',
        Path(os.environ.get('LOCALAPPDATA', '')) / 'Citro Labs/ego lite/Application/ego.exe',
        Path(os.environ.get('PROGRAMFILES', 'C:/Program Files')) / 'Google/Chrome/Application/chrome.exe',
        Path(os.environ.get('PROGRAMFILES', 'C:/Program Files')) / 'Microsoft/Edge/Application/msedge.exe',
        Path(os.environ.get('PROGRAMFILES(X86)', 'C:/Program Files (x86)')) / 'Microsoft/Edge/Application/msedge.exe',
        Path(os.environ.get('LOCALAPPDATA', '')) / 'Google/Chrome/Application/chrome.exe',
    ]
    return next((str(path) for path in candidates if path.is_file()), None)


def status(config):
    try:
        ffmpeg = bool(media_tools.ffmpeg_bin())
    except (OSError, RuntimeError):
        ffmpeg = False
    return {'http': {'available': True, 'enabled': config.get('http_enabled', True)},
            'yt_dlp': {'available': importlib.util.find_spec('yt_dlp') is not None, 'enabled': config.get('yt_dlp_enabled', True)},
            'ffmpeg': {'available': ffmpeg},
            'browser': {'available': bool(browser_path()) and importlib.util.find_spec('playwright') is not None,
                        'enabled': config.get('browser_enabled', True), 'concurrency': 2, 'timeout_sec': 18}}


def validate_video(path, *, max_bytes=MAX_BYTES):
    from .media_parser import ParseStageError
    path = Path(path)
    if not path.is_file() or path.is_symlink() or not 0 < path.stat().st_size <= max_bytes:
        raise ParseStageError('decode_verify', '未得到有效媒体文件或文件超过下载上限')
    from .matrix_media import probe
    try:
        streams, duration_ms = probe(path)
    except subprocess.TimeoutExpired as exc:
        raise ParseStageError('timeout', '视频探测超时') from exc
    if 'video' not in streams or duration_ms <= 0:
        raise ParseStageError('decode_verify', '下载结果不是有效视频')
    if FULL_DECODE_CHECK:
        from .matrix_media import _READ_FLAGS
        # Full decoding scales with running time. Keep the 20 s short-clip
        # budget, allow one second per 30 s of video and cap each attempt.
        decode_timeout = min(120, max(20, (duration_ms + 29999) // 30000))
        try:
            # Uppercase V excludes embedded cover art. Audio-only files with a
            # poster are not playable video, even when the container has a duration.
            result = subprocess.run([media_tools.ffmpeg_bin(), '-nostdin', '-v', 'error', '-xerror',
                                     '-abort_on', 'empty_output_stream', *_READ_FLAGS,
                                     '-i', str(path), '-map', '0:V:0', '-map', '0:a:0?', '-f', 'null', '-'],
                                    capture_output=True, timeout=decode_timeout,
                                    creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
        except subprocess.TimeoutExpired as exc:
            raise ParseStageError('timeout', '视频完整性检查超时') from exc
        if result.returncode or result.stderr:
            raise ParseStageError('decode_verify', '视频完整性检查失败')
    return path


def _worker(engine, url, config, platform, folder, timeout):
    if os.getenv('LAIKE_OFFLINE') == '1':
        raise ValueError('离线环境不启动外网下载引擎')
    allow_url(url)
    process = subprocess.Popen([sys.executable, '-m', 'app.media_parser_worker'], stdin=subprocess.PIPE,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               cwd=str(Path(__file__).resolve().parents[1]),
                               creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
    try:
        output, _ = process.communicate(json.dumps({'engine': engine, 'url': url, 'config': config,
                                                  'platform': platform, 'folder': str(folder)}).encode(), timeout=timeout)
        result = json.loads(output)
        if result.get('needs_user_action'):
            from .media_parser import UserActionRequired
            raise UserActionRequired('页面要求验证或登录，请自行处理或上传本地素材')
        if process.returncode or result.get('error'):
            from .media_parser import ParseStageError
            raise ParseStageError(result.get('failed_stage', 'public_extract'), '本地引擎未取得可用媒体')
        return result
    except subprocess.TimeoutExpired:
        raise TimeoutError('本地引擎达到时间限制') from None
    finally:
        if process.poll() is None:
            if os.name == 'nt':
                subprocess.run(['taskkill', '/PID', str(process.pid), '/T', '/F'], capture_output=True,
                               creationflags=subprocess.CREATE_NO_WINDOW, timeout=5)
            else:
                process.kill()
            process.communicate()


def yt_dlp_download(url, config, platform, folder):
    return _worker('yt_dlp', url, config, platform, folder, 60)


def browser_download(url, config, platform, folder):
    if not BROWSER_SLOTS.acquire(blocking=False):
        raise ValueError('浏览器解析繁忙，请稍后重试')
    try:
        return _worker('browser', url, config, platform, folder, 18)
    finally:
        BROWSER_SLOTS.release()


def run_yt_dlp(url, config, platform, folder, *, factory=None):
    from yt_dlp import YoutubeDL
    from yt_dlp.networking.common import Response
    from .media_parser import configure_client, needs_user_action, ParseStageError, UserActionRequired, platform_for
    from .parsers import douyin
    allow_url(url)
    target_id = douyin.work_id(url) if platform == 'douyin' else ''
    if platform == 'douyin' and douyin.is_gallery(url):
        raise ParseStageError('target_mismatch', '图集不能按单条视频下载')

    def check_target(info):
        if target_id and str((info or {}).get('id', '')) != target_id:
            raise ParseStageError('target_mismatch', '下载器未返回指定的抖音作品')

    deadline = time.monotonic() + 55
    total = 0
    verification = False
    with network_client(config) as client:
        configure_client(client, platform, config)

        class GuardedYoutubeDL(YoutubeDL):
            def process_info(self, info):
                if platform == 'douyin' and not target_id:
                    raise ParseStageError('target_mismatch', '尚未确定抖音作品编号')
                check_target(info)
                formats = info.get('requested_formats') or [info]
                if any(item.get('protocol') not in ('http', 'https', 'm3u8_native', 'http_dash_segments') for item in formats):
                    raise ValueError('仅允许本地下载器支持的媒体协议')
                return super().process_info(info)

            def urlopen(self, request):
                nonlocal total, verification
                target = request if isinstance(request, str) else request.url
                headers = httpx.Headers(self.params.get('http_headers', {}))
                headers.update(getattr(request, 'headers', {}) or {})
                headers = {k: v for k, v in headers.items() if k.lower() not in ('authorization', 'host')}
                # Extractor cookies may accompany only requests to this platform.
                # The owner's cookies remain in the separate domain-scoped HTTP jar.
                initial_host = urlsplit(target).hostname
                credentials = True
                cookie_platform = platform_for(target)
                for hop in range(6):
                    entry = hop == 0 and target == url and ai_http.is_share_entry(target)
                    if entry:
                        ai_http.check_url(target, media=True, share_entry=True)
                    else:
                        ai_http.check_url(target, media=True)
                    credentials = credentials and urlsplit(target).hostname == initial_host and urlsplit(target).scheme == 'https'
                    if not credentials or cookie_platform != platform or platform_for(target) != platform:
                        headers = {k: v for k, v in headers.items() if k.lower() != 'cookie'}
                    outgoing_headers = dict(headers)
                    if credentials and platform_for(target) == platform and 'cookie' not in outgoing_headers:
                        extractor_cookie = self.cookiejar.get_cookie_header(target)
                        if extractor_cookie:
                            # Preserve CookieJar domain/path/expiry rules on each hop;
                            # explicit owner values win when both jars hold a name.
                            scoped = httpx.Request('GET', target)
                            client.cookies.set_cookie_header(scoped)
                            pairs = dict(cookie_pairs(extractor_cookie))
                            pairs.update(cookie_pairs(scoped.headers.get('cookie', '')))
                            outgoing_headers['cookie'] = '; '.join(f'{key}={value}' for key, value in pairs.items())
                    if time.monotonic() >= deadline:
                        raise TimeoutError()
                    from .media_parser import public_stream
                    with public_stream(client, getattr(request, 'method', 'GET'), target, headers=outgoing_headers,
                                       content=getattr(request, 'data', None), allow_credentials=credentials and platform_for(target)==platform, share_entry=entry) as response:
                        if response.is_redirect:
                            target = urljoin(target, response.headers['location'])
                            continue
                        content = io.BytesIO()
                        for chunk in response.iter_bytes(65536):
                            total += len(chunk)
                            if total > MAX_BYTES:
                                raise ParseStageError('download', '下载超过大小限制')
                            if time.monotonic() >= deadline:
                                raise TimeoutError('下载超时')
                            content.write(chunk)
                        kind = response.headers.get('content-type', '').lower()
                        if 'json' in kind and platform == 'douyin':
                            try:
                                _douyin_detail_json(target, json.loads(content.getvalue()))
                            except UserActionRequired:
                                verification = True
                                raise
                            except (ValueError, RecursionError):
                                pass
                        elif (response.is_error or 'text/html' in kind) and needs_user_action(content.getvalue()[:65536].decode('utf-8', errors='replace')):
                            verification = True
                            raise UserActionRequired('需要自行验证或登录')
                        response.raise_for_status()
                        content.seek(0)
                        return Response(content, str(response.url), dict(response.headers), response.status_code)
                raise ValueError('重定向过多')

        class QuietLogger:
            def debug(self, *args): pass
            def warning(self, *args): pass
            def error(self, *args): pass

        def bounded(progress):
            if progress.get('downloaded_bytes', 0) > MAX_BYTES:
                raise ParseStageError('download', '下载超过大小限制')
            if time.monotonic() >= deadline:
                raise TimeoutError('下载超时')

        options = {'outtmpl': str(Path(folder) / 'media.%(ext)s'), 'ffmpeg_location': media_tools.ffmpeg_bin(),
                   'merge_output_format': 'mp4', 'format': 'best[ext=mp4]/bestvideo[ext=mp4]+bestaudio/best',
                   'max_filesize': MAX_BYTES, 'socket_timeout': 10, 'retries': 0, 'fragment_retries': 0,
                   'noplaylist': True, 'playlistend': 1, 'quiet': True, 'no_warnings': True, 'logger': QuietLogger(),
                   'progress_hooks': [bounded], 'http_headers': {'Referer': REFERERS.get(platform, '')},
                   'hls_prefer_native': True, 'external_downloader': None, 'enable_file_urls': False,
                   'allowed_extractors': ['default'], 'cachedir': False, 'concurrent_fragment_downloads': 1}
        try:
            with (factory or GuardedYoutubeDL)(options) as downloader:
                info = downloader.extract_info(url, download=True)
        finally:
            if verification:
                raise UserActionRequired('需要自行验证或登录')
        check_target(info)
        paths = [p for p in Path(folder).glob('media.*') if p.suffix in ('.mp4', '.webm', '.mkv', '.mov')
                 and not p.is_symlink() and p.is_file() and 0 < p.stat().st_size <= MAX_BYTES]
        if not paths:
            raise ParseStageError('download', '未取得完整视频')
        # The parent validates the final file, outside the worker's time budget.
        path = next((p for p in paths if p.stem == 'media'), paths[0])
        result = {'local_video': str(path), 'title': str((info or {}).get('title', ''))[:500],
                  'copy_text': str((info or {}).get('description', ''))[:8000]}
        if target_id:
            result['_matched_id'] = target_id
        return result


def _douyin_detail_json(url, body):
    """Inspect response status fields, never arbitrary comment text or UI labels."""
    from .media_parser import needs_user_action, UserActionRequired
    path = set(urlsplit(url).path.lower().split('/'))
    if path.intersection({'comment', 'comments', 'emoji', 'sticker'}):
        return False
    if isinstance(body, dict):
        for key in ('status_msg', 'statusMsg', 'message', 'error', 'error_msg', 'msg'):
            value = body.get(key)
            if isinstance(value, str) and needs_user_action(value):
                raise UserActionRequired('需要自行验证或登录')
    return True


def _douyin_result(result, captured, redirects, page_url):
    """Join only exact work matches. Range responses supply URLs, never bytes."""
    from .media_parser import ParseStageError
    from .parsers import douyin
    from .parsers.common import finish
    expected = douyin.work_id(page_url)
    matched = [item for item in captured if expected and item.get('_matched_id') == expected]
    if matched:
        if result.get('_matched_id') == expected:
            matched.insert(0, result)
        for field in ('title', 'copy_text', 'cover_url'):
            result[field] = next((item[field] for item in matched if item.get(field)), result.get(field))
        result['image_urls'] = next((item['image_urls'] for item in matched if item.get('image_urls')), [])
        result['_matched_id'] = expected
        result.pop('_mismatch', None)
        finish(result, [u for item in matched for u in item.get('video_candidates', [])])
    elif result.get('_mismatch'):
        raise ParseStageError('target_mismatch', '页面作品与指定抖音作品不一致')
    if result.get('image_urls') or douyin.is_gallery(page_url):
        result['content_type'] = 'image_set'
        return finish(result, [])
    candidates = result.get('video_candidates', [])
    extra = [dest for source, dest in redirects if source in candidates]
    result['content_type'] = 'video'
    return finish(result, list(dict.fromkeys([*candidates, *extra]))[:12])


def run_browser(url, config, platform, folder, *, playwright_factory=None):
    from playwright.sync_api import sync_playwright, TimeoutError as PlaywrightTimeoutError
    from .media_parser import (configure_client, page_metadata, public_stream, UserActionRequired,
                               needs_user_action, platform_for, ParseStageError, find_values)
    from .parsers import ADAPTERS, douyin
    executable = browser_path()
    if not executable:
        raise ValueError('未检测到本机 Ego Lite、Chrome 或 Edge')
    allow_url(url)
    is_douyin = platform == 'douyin'
    target_id = douyin.work_id(url) if is_douyin else ''
    deadline = time.monotonic() + 15
    browser = context = None
    media = []
    captured_metadata = []
    redirects = []
    initial_request = True
    action_required = False
    navigation_failure = ''
    total = 0
    with network_client(config, 4) as client, (playwright_factory or sync_playwright)() as runtime:
        configure_client(client, platform, config)
        try:
            # Non-persistent launch and context. Never attach to an existing profile.
            browser = runtime.chromium.launch(executable_path=executable, headless=True, timeout=4000)
            context = browser.new_context(service_workers='block', accept_downloads=False)
            context.set_default_timeout(3000)
            cookies = [{'name': key, 'value': value, 'url': REFERERS[platform]} for key, value in cookie_pairs(config.get('cookies', {}).get(platform, ''))]
            if cookies:
                context.add_cookies(cookies)

            def route_request(route):
                nonlocal action_required, total, initial_request, navigation_failure
                request = route.request
                try:
                    if action_required or time.monotonic() >= deadline:
                        return route.abort()
                    entry = initial_request and request.url == url and ai_http.is_share_entry(url)
                    initial_request = False
                    target = ai_http.check_url(request.url, media=True, share_entry=True) if entry else ai_http.check_url(request.url, media=True)
                    # All browser requests pass through the public-IP-pinning HTTP transport.
                    headers = {k: v for k, v in request.headers.items() if k.lower() in ('accept', 'user-agent', 'range', 'content-type', 'referer', 'origin')}
                    with public_stream(client, request.method, target, headers=headers, content=request.post_data, allow_credentials=urlsplit(target).hostname == urlsplit(url).hostname, share_entry=entry) as response:
                        chunks, size = [], 0
                        for chunk in response.iter_bytes(65536):
                            size += len(chunk); total += len(chunk)
                            if total > MAX_BYTES or time.monotonic() >= deadline:
                                raise TimeoutError()
                            chunks.append(chunk)
                        content = b''.join(chunks)
                        kind = response.headers.get('content-type', '').lower()
                        is_html = 'text/html' in kind or content[:128].lstrip().lower().startswith((b'<html', b'<!doctype', b'<body'))
                        if (is_html or (not is_douyin and 'json' in kind)) and needs_user_action(content.decode('utf-8', errors='replace')):
                            raise UserActionRequired('需要自行验证或登录')
                        length = response.headers.get('content-length')
                        complete = not length or not length.isdigit() or int(length) == (response.num_bytes_downloaded or size)
                        inspect_json = ('json' in kind or (is_douyin and content[:128].lstrip().startswith((b'{', b'['))))
                        if inspect_json and complete and (not is_douyin or platform_for(target) == 'douyin'):
                            try:
                                payload = json.loads(content)
                            except (ValueError, RecursionError):
                                payload = None
                            if platform == 'kuaishou' and any(v == 2 for v in find_values(payload, 'result')):
                                raise UserActionRequired('需要自行验证或登录')
                            adapter = ADAPTERS.get(platform)
                            detail = not is_douyin or _douyin_detail_json(target, payload)
                            if adapter and detail and payload and response.status_code == 200:
                                # During navigation page.url may still point to about:blank.
                                try:
                                    extracted = adapter.extract(payload, url if target_id else page.url)
                                except (ValueError, RecursionError, TypeError):
                                    extracted = {}
                                if ((not is_douyin or extracted.get('_matched_id'))
                                        and (extracted.get('video_candidates') or extracted.get('image_urls'))):
                                    captured_metadata.append(extracted)
                        if is_douyin and kind.startswith('video/') and response.status_code in (200, 206) and complete:
                            # Multiple recommendations may be preloaded. A response only
                            # belongs to the current work if its source URL matches exactly.
                            origin = getattr(request, 'redirected_from', None)
                            for _ in range(5):
                                if not origin:
                                    break
                                if dest := douyin.media_url(target):
                                    redirects.append((origin.url, dest))
                                origin = getattr(origin, 'redirected_from', None)
                        elif not is_douyin and kind.startswith('video/') and response.status_code == 200 and complete and size >= 32 * 1024:
                            path = Path(folder) / f'captured-{len(media)}.mp4'
                            path.write_bytes(content)
                            media.append(path)
                        response_headers = {k: v for k, v in response.headers.items() if k.lower() not in ('content-encoding', 'content-length', 'transfer-encoding')}
                        route.fulfill(status=response.status_code, headers=response_headers, body=content)
                except UserActionRequired:
                    action_required = True
                    route.abort()
                except (TimeoutError, httpx.TimeoutException, httpx.NetworkError, OSError) as exc:
                    if request.url == url:
                        navigation_failure = 'timeout' if isinstance(exc, (TimeoutError, httpx.TimeoutException)) else 'network'
                    route.abort()
                except Exception:
                    route.abort()

            context.route('**/*', route_request)
            page = context.new_page()
            try:
                page.goto(url, wait_until='domcontentloaded', timeout=max(1, int((deadline - time.monotonic()) * 1000)))
                # The HTML can be a routing shell. Allow asynchronous detail data
                # to arrive without waiting for unrelated long-lived requests.
                html = None
                for _ in range(48 if is_douyin else 8):
                    if action_required or needs_user_action(page.locator('body').inner_text(timeout=500)):
                        raise UserActionRequired('需要自行验证或登录')
                    if is_douyin:
                        douyin.check_destination(url, page.url)
                    current = page.content()
                    if current != html:
                        html = current
                        result = page_metadata(html, page.url)
                    if media or captured_metadata or result.get('video_url') or result.get('image_urls') or time.monotonic() >= deadline - .5:
                        break
                    page.wait_for_timeout(250)
            except Exception as exc:
                if action_required:
                    raise UserActionRequired('需要自行验证或登录') from None
                if navigation_failure:
                    raise ParseStageError(navigation_failure, '加载作品页失败') from None
                if isinstance(exc, PlaywrightTimeoutError) or time.monotonic() >= deadline:
                    raise TimeoutError('加载作品页超时') from None
                raise
            if action_required:
                raise UserActionRequired('需要自行验证或登录')
            result = page_metadata(page.content(), page.url)
            if is_douyin:
                douyin.check_destination(url, page.url)
                return _douyin_result(result, captured_metadata, redirects, page.url)
            if captured_metadata:
                from .parsers.common import finish
                finish(result, [*result.get('video_candidates', []), *[u for item in captured_metadata for u in item.get('video_candidates', [])]])
                result['image_urls'] = list(dict.fromkeys([*result.get('image_urls', []), *[u for item in captured_metadata for u in item.get('image_urls', [])]]))
            if media:
                for path in media:
                    try:
                        result['local_video'] = str(validate_video(path))
                        break
                    except ValueError:
                        continue
            return result
        except PlaywrightTimeoutError as exc:
            raise TimeoutError('浏览器解析超时') from exc
        finally:
            try:
                if context:
                    context.close()
            finally:
                if browser:
                    browser.close()
