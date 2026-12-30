"""Pure Beijing scheduling and stable, platform-aware stock allocation."""
from collections import Counter
from datetime import datetime, time, timedelta, timezone

BJ = timezone(timedelta(hours=8))


def schedule(at: datetime, kind: str, weekdays: list[int], start: str | None, end: str | None,
             run_at: datetime | None, daily: int, total: int) -> list[datetime]:
    at = at.astimezone(BJ)
    if kind == "once":
        if not run_at:
            raise ValueError("一次性计划必须指定执行时间")
        when = run_at.astimezone(BJ) if run_at.tzinfo else run_at.replace(tzinfo=BJ)
        if when <= at:
            raise ValueError("请设置未来的执行时间")
        return [when] * total
    if not start or not end or start >= end:
        raise ValueError("请选择有效的每日时间范围")
    if kind == "weekdays" and not set(weekdays).intersection(range(1, 8)):
        raise ValueError("请选择执行星期（周一至周日为 1 至 7）")
    opening, closing = time.fromisoformat(start), time.fromisoformat(end)
    earliest = at.replace(second=0, microsecond=0) + timedelta(minutes=1)
    day = at.date()
    slots = []
    while len(slots) < total:
        if kind == "daily" or day.isoweekday() in weekdays:
            left = max(earliest, datetime.combine(day, opening, BJ))
            right = datetime.combine(day, closing, BJ)
            if left < right:
                count = min(daily, total - len(slots))
                slots.extend(left + (right - left) * i / count for i in range(count))
        day += timedelta(days=1)
    return slots


def assign(platforms: list[str], items: list[dict], reuse: bool) -> list[int | None]:
    """Return the item index for every slot. Preserve earlier matches when stock is short."""
    choices = {p: [i for i, item in enumerate(items) if p in item["platforms"]]
               for p in set(platforms)}
    result = [None] * len(platforms)
    if reuse:
        next_index = Counter()
        for slot, platform in enumerate(platforms):
            pool = choices[platform]
            if pool:
                result[slot] = pool[next_index[platform] % len(pool)]
                next_index[platform] += 1
        return result

    owner = {}

    def place(slot, tried):
        # All slots for the same platform have identical candidate lists.
        platform = platforms[slot]
        if platform in tried:
            return False
        tried.add(platform)
        pool = choices[platform]
        free = next((i for i in pool if i not in owner), None)
        if free is None:
            free = next((i for i in pool if place(owner[i], tried)), None)
        if free is None:
            return False
        owner[free] = slot
        result[slot] = free
        return True

    for slot in range(len(platforms)):
        place(slot, set())
    return result
