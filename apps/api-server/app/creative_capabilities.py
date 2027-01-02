"""Capabilities implemented by our adapters, intersected with upstream and tariff limits."""
from pathlib import Path
import re

from PIL import Image, UnidentifiedImageError

from .core import fail


def project_capabilities(provider, model, spec_limit=None, capability='video_gen'):
    code = model.get('id') or model.get('model_code') or ''
    modes, maximum, audio = ['text'], 0, 'unsupported'
    if capability == 'video_gen':
        if provider == 'qlmai':
            audio = 'fixed_on'
            if code == 'h3-video-frames':
                modes = ['first_last_frame']
            elif code in ('h3-video', 'h3-video-flex', 'h3-video-prism'):
                modes, maximum = ['text', 'reference_images'], 9
        elif provider == 'local_demo':
            modes, maximum, audio = ['text', 'first_last_frame', 'reference_images'], 9, 'toggle'
        elif provider == 'kling':
            # The image2video adapter accepts one reference image and an optional tail.
            modes, maximum = ['text', 'reference_images', 'first_last_frame'], 1
        elif provider in ('bailian', 'jimeng'):
            # Unknown models are silent unless their catalog explicitly opts in.
            pattern = r'wan2\.(?:5|6)(?:-|$)' if provider == 'bailian' else r'(?:doubao-)?seedance-(?:1-5|2)(?:-|$)'
            if model.get('supports_audio') is True or re.match(pattern, code):
                audio = 'toggle'
    elif provider == 'local_demo':
        modes, maximum = ['text', 'reference_images'], 12
    if provider == 'joojo':
        maximum = min(model.get('ref_images') or 0, 12)
        if maximum:
            modes = ['text', 'reference_images']
    declared = model.get('ref_images')
    if declared is not None:
        maximum = min(maximum, max(0, declared))
    if spec_limit is not None:
        maximum = min(maximum, max(0, spec_limit))
    if not maximum:
        modes = [mode for mode in modes if mode != 'reference_images']
    declared_modes = model.get('supported_modes')
    if declared_modes is not None:
        modes = [mode for mode in modes if mode in declared_modes]
    if model.get('supports_audio') is False and audio == 'toggle':
        audio = 'unsupported'
    result = {'supported_modes': modes, 'supports_audio': audio == 'toggle',
              'audio_mode': audio, 'max_ref_images': maximum}
    if capability == 'video_gen' and provider == 'qlmai' and code == 'h3-video-frames':
        durations = model.get('durations') or list(range(4, 16))
        result.update(durations=[d for d in durations if 4 <= d <= 15], min_duration_sec=4, max_duration_sec=15)
    return result


def image_info(path, *, qlmai=False):
    path = Path(path)
    maximum = 24 * 1024 * 1024
    if not path.is_file() or path.is_symlink() or not 0 < path.stat().st_size <= maximum:
        raise ValueError('图片须为不超过 24 MiB 的有效本地图片')
    try:
        with Image.open(path, formats=('PNG', 'JPEG', 'WEBP')) as image:
            width, height, kind = image.width, image.height, image.format
            if width * height > (12_000_000 if qlmai else 24_000_000):
                raise ValueError('图片总像素超过上限')
            if qlmai and min(width, height) < 64:
                raise ValueError('千里马参考图片宽高至少为 64 像素')
            image.verify()
        # verify checks structure; decoding catches truncated pixel data as well.
        with Image.open(path) as image:
            image.load()
    except (OSError, UnidentifiedImageError, Image.DecompressionBombError) as exc:
        raise ValueError('请使用完整的 PNG、JPEG 或 WebP 图片') from exc
    return {'content_type': {'PNG': 'image/png', 'JPEG': 'image/jpeg', 'WEBP': 'image/webp'}[kind],
            'width': width, 'height': height}


def resolve_image_paths(db, merchant, params):
    from . import assets
    ids = list(params.get('ref_asset_ids') or [])
    ids += [params.get(key) for key in ('first_frame_asset_id', 'last_frame_asset_id') if params.get(key)]
    result = {}
    for asset_id in dict.fromkeys(ids):
        asset = assets.get_asset(db, merchant.id, asset_id)
        if asset.media_type != 'image':
            fail(40001, '所选素材必须为图片')
        path = assets.asset_path(asset)
        try:
            image_info(path)
        except ValueError as exc:
            fail(40001, str(exc))
        result[asset_id] = path
    return result


def validate_generation(db, merchant, params, selected, *, duration, spec_limit, video=True):
    """Normalize once for both authoritative quotes and paid execution."""
    refs = list(params.get('ref_asset_ids') or [])
    first, last = params.get('first_frame_asset_id'), params.get('last_frame_asset_id')
    mode = params.get('generation_mode') or ('reference_images' if refs else 'first_last_frame' if first or last else 'text')
    modes = selected.get('supported_modes') or ['text']
    maximum = min(selected.get('max_ref_images', 0), spec_limit)
    if mode not in modes:
        fail(40001, '所选模型不支持此生成方式，请切换支持的模型')
    if len(set(refs)) != len(refs):
        fail(40001, '请勿重复选择参考图')
    if mode == 'text' and (refs or first or last):
        fail(40001, '按文字生成不可传入图片')
    if mode == 'first_last_frame':
        if selected.get('provider_type') == 'kling' and not first:
            fail(40001, '可灵首尾帧生成需要首帧图片')
        if not video or not (first or last) or refs:
            fail(40001, '首尾帧生成至少选择一帧，且不可混传参考图')
        durations = selected.get('durations') or []
        maximum_duration = max(durations) if durations else selected.get('max_duration_sec', 15)
        minimum_duration = min(durations) if durations else selected.get('min_duration_sec', 1)
        if not minimum_duration <= duration <= maximum_duration or (durations and duration not in durations):
            fail(40001, '首尾帧生成须使用模型原生单段时长，不支持跨段拼接')
    if mode == 'reference_images' and (not refs or len(refs) > maximum or first or last):
        fail(40001, f'参考图片生成须选择 1 至 {maximum} 张图片，且不可混传首尾帧')
    durations = selected.get('durations') or []
    if video and mode != 'first_last_frame' and durations and duration not in durations and not (selected.get('provider_type') == 'joojo' and duration > max(durations)):
        fail(40001, '请选择模型支持的时长')
    if video and selected.get('provider_type') == 'qlmai' and duration > 15 and str(params.get('resolution', '')).lower() in ('960p', '1080p'):
        fail(40001, '960p / 1080p 最高支持 15 秒，超过 15 秒请选择 768p、720p 或 480p')
    audio = params.get('generate_audio')
    if audio is not None:
        audio_mode = selected.get('audio_mode', 'unsupported')
        if (audio_mode == 'unsupported' and audio) or (audio_mode == 'fixed_on' and not audio):
            fail(40001, '所选模型不支持此音频设置')
    paths = resolve_image_paths(db, merchant, params)
    if selected.get('provider_type') == 'qlmai':
        for path in paths.values():
            try:
                image_info(path, qlmai=True)
            except ValueError as exc:
                fail(40001, str(exc))
    return {'generation_mode': mode, 'ref_asset_ids': refs, 'first_frame_asset_id': first,
            'last_frame_asset_id': last, 'generate_audio': audio, 'extra_notes': params.get('extra_notes') or '',
            'draft_id': params.get('draft_id')}
