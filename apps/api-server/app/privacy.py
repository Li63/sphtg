"""Keep provider credentials and signed URLs out of application and access logs."""
import logging
import re


class Redact(logging.Filter):
    query = re.compile(r"""\?[^\s"'<>]*""")
    secret = re.compile(
        r"""(?ix)(\b(?:\w*password|\w*api_key|\w*access_key_(?:id|secret)|\w*token|"""
        r"""signature|authorization)\b["']?\s*[:=]\s*["']?)(?:bearer\s+)?[^"'\s,}]+"""
    )
    bearer = re.compile(r"(?i)\bbearer\s+\S+")

    def clean(self, value):
        text = self.query.sub("?***", value)
        return self.bearer.sub("Bearer ***", self.secret.sub(r"\1***", text))

    def filter(self, record):
        # uvicorn.access formats five positional arguments, including the path.
        if record.name == "uvicorn.access" and isinstance(record.args, tuple):
            record.args = tuple(self.clean(item) if isinstance(item, str) else item for item in record.args)
        else:
            record.msg, record.args = self.clean(record.getMessage()), ()
        return True


def install_filters():
    for name in ("laike", "httpx", "httpx2", "uvicorn.access", "uvicorn.error",
                 "uvicorn.asgi", "websockets.server", "websockets.client"):
        logger = logging.getLogger(name)
        if not any(isinstance(item, Redact) for item in logger.filters):
            logger.addFilter(Redact())
