"""Network-free publishing protocol constants shared by fixed publishers.

Desktop publisher agents may import this module safely.  Cloud progress
callbacks live in :mod:`app.progress` and deliberately depend on this module,
never the other way around.
"""

SUBMIT_STATE_FINAL_STARTED = "final_submit_started"
SUBMIT_STATE_FINAL_CONTINUATION = "final_submit_continuation"
SUBMIT_STATE_FINAL_CONTINUATION_END = "final_submit_continuation_end"

# Body repair is deliberately a pre-submit protocol.  It contains no submit
# callback or checkpoint transition, so a fallback write can never publish an
# article as a side effect.
MAX_BODY_WRITE_STRATEGIES = 3
BODY_WRITE_REASON_FORMAT_REPAIR_EXHAUSTED = "format_repair_exhausted"
