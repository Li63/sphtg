"""Bounded, ordered URL collection from already public structured data."""
from ..media_parser import _url, metadata, find_values, target_document

def urls(value):
    if isinstance(value, str):
        return [u] if (u := _url(value, video=True)) else []
    if isinstance(value, list):
        return list(dict.fromkeys(u for item in value[:500] for u in urls(item)))
    if isinstance(value, dict):
        return list(dict.fromkeys(u for key in ('url', 'url_list', 'urlList', 'masterUrl', 'backupUrls', 'baseUrl', 'base_url', 'backup_url', 'backupUrl', 'src') for u in urls(value.get(key))))
    return []

def candidates(data, keys):
    return list(dict.fromkeys(u for key in keys for value in find_values(data, key) for u in urls(value)))

def finish(result, values):
    result['video_candidates'] = list(dict.fromkeys(values))
    result['video_url'] = next(iter(result['video_candidates']), '')
    return result
