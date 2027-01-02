"""Isolated local engine entry point. Credentials enter only through stdin."""
import json
import sys
import subprocess

import httpx

from .media_parser import UserActionRequired, ParseStageError
from .media_parser_local import run_browser, run_yt_dlp


def main():
    try:
        request = json.loads(sys.stdin.buffer.read(100000))
        engine = run_browser if request['engine'] == 'browser' else run_yt_dlp
        result = engine(request['url'], request['config'], request['platform'], request['folder'])
    except UserActionRequired:
        result = {'needs_user_action': True}
    except ParseStageError as exc:
        result = {'error': 'engine_failed', 'failed_stage': exc.stage}
    except (TimeoutError, httpx.TimeoutException, subprocess.TimeoutExpired):
        result = {'error': 'engine_failed', 'failed_stage': 'timeout'}
    except (httpx.NetworkError, httpx.RemoteProtocolError, ConnectionError):
        result = {'error': 'engine_failed', 'failed_stage': 'network'}
    except Exception:
        result = {'error': 'engine_failed'}
    sys.stdout.write(json.dumps(result))


if __name__ == '__main__':
    # The parent validates the entire stream once, after this short-lived worker.
    from . import media_parser_local
    media_parser_local.FULL_DECODE_CHECK = False
    main()
