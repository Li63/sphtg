import re
from .common import metadata, target_document, candidates, find_values, finish

def extract(documents, url):
    match = re.search(r'/(?:explore|discovery/item)/([\w-]+)', url)
    data = target_document(documents, match[1], ('noteId', 'note_id'), 'noteDetailMap') if match else documents
    result = metadata(data)
    videos = find_values(data, 'video') + find_values(data, 'mediaV2')
    values = candidates(videos, ('stream', 'masterUrl', 'playUrl', 'url_list', 'backupUrls'))
    # Stream maps retain codec and backup ordering.
    def stream_urls(value):
        if isinstance(value, list):
            return [u for item in value for u in stream_urls(item)]
        if isinstance(value, dict):
            from .common import urls
            return urls(value) if 'masterUrl' in value else [u for item in value.values() for u in stream_urls(item)]
        return []
    values = list(dict.fromkeys(stream_urls(videos) + values))
    for origin in find_values(videos, 'originVideoKey'):
        if isinstance(origin, str) and re.fullmatch(r'[\w/.-]+', origin) and '..' not in origin:
            values.append('https://sns-video-bd.xhscdn.com/' + origin)
    finish(result, values)
    if values:
        result['image_urls'] = []
    return result
