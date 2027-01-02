from .common import metadata, finish, candidates

def extract(documents, url):
    result = finish(metadata(documents), candidates(documents, ('video_url', 'play_addr', 'playUrl')))
    result['next_action'] = '公开页面暂无完整视频直链，请上传本地视频继续'
    return result
