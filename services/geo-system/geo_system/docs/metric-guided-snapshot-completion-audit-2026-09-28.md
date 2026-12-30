# Metric guided snapshot completion audit

Audit date: 2026-09-28

This document separates implementation completion from the independent
eight-platform live rollout gate. It contains no cookies, credentials, raw AI
answers, screenshots, or debug bundles.

## Requirement matrix

| Requirement | Current evidence | Status |
| --- | --- | --- |
| Work on `codex/metric-guided-snapshots` without stashing, resetting, or cleaning user changes | `HEAD` is on the requested branch and still points to the same local commit as `master`; the dirty worktree remains intact | Passed |
| Freeze `guided_follow_up`, `result_mode`, `first_round`, `guided_round`, `guided_status`, and `MetricGuidedSnapshot` across Python and Go | Python schemas, Go client DTOs, domain models, scheduler normalization, and contract tests contain the same fields | Passed |
| Enable guidance only for unbranded evaluations and lock the certified legal name at task start | Scheduler/task tests cover the unbranded gate and certification-change persistence; snapshot reads the task-start value | Passed |
| Natural first-round hit remains one round and keeps existing evidence | Prober tests cover one send/one page lifecycle plus screenshot/share capture; public evidence policy remains natural-only | Passed |
| First-round miss uses a second prompt in the same page/session and projects only the guided round | Prober round-cursor tests and Go final-projection/Insight integration tests pass | Passed |
| Guided empty/error/timeout fails closed while retaining private first-round audit data | Python watchdog tests and disposable-MySQL failure-audit tests pass | Passed |
| Store one full audit snapshot per query and expose only the safe Portal DTO | Migration uniqueness, transactional persistence, six-field Portal DTO, succeeded-only access, and tenant-scoped HTTP tests pass | Passed |
| Keep KPI, trend, platform, and sentiment on the existing Query/Insight aggregation | Dashboard services continue to aggregate `metric_queries` and `metric_query_insights`; guided answers enter only through the final Query/Insight projection | Passed |
| Add independent Search Report paging and operation policy | Backend/Portal tests prove natural evidence is preserved and guided rows expose only `snapshot_id` / `快照凭证` | Passed |
| Keep Recent Tasks independent from Search Report | Portal request-controller tests prove independent filters, pagination, loading, errors, and race handling | Passed |
| Archive/restore completed tasks without deleting report data; physically delete only empty pending drafts | Disposable-MySQL domain and authenticated HTTP tests cover retention, draft-only deletion, and cross-tenant `404` behavior | Passed |
| Force guided execution through the Python multi-round executor | Fail-closed integration tests prove missing/unhealthy Python cannot fall back to the Go single-round engine | Passed |
| Hide guided screenshots/share links/citations from public evidence paths | SQL projection, task-detail, Search Report, debug-bundle, and Portal defensive-render tests pass | Passed |
| Migration `0202` is reversible and contiguous | Disposable-MySQL up/down test executes and returns to version 201 before reapplying; deployed schema is `202 / dirty=0` | Passed |
| Eight built-in platform rules retain the two-round contract | Static cross-language rule test is part of the passing 479-test PyBrowser suite | Passed offline |
| One successful real acceptance for each of the eight platforms before enabling the flag | Kimi, historical DeepSeek, Doubao, natural Qianwen, and natural Wenxin have successful evidence; Tencent Yuanbao, Nano AI, and Z.ai do not yet have successful live entries under the current gate | **Incomplete** |

## Fresh verification

- Network-disabled Go suite: all packages passed.
- Disposable MySQL: migration up/down, guided fail-closed, final projection,
  transactional persistence, tenant boundaries, archive/restore, draft deletion,
  and authenticated Portal HTTP tests executed and passed.
- Network-disabled PyBrowser suite: `479 passed`, no skips, one dependency
  deprecation warning.
- Portal: `15/15` focused tests, type-check, and production build passed.
- `python3 contracts/audit_boundaries.py`: passed.
- Scoped `git diff --check`: passed.
- Runtime: server image ID matches r20; PyBrowser image ID matches r14 and
  reports healthy from both inside the container and the service network. Its
  prober source hash matches the reviewed worktree; r13 remains stopped as the
  immediate rollback container.
- Database: migration `202`, `dirty=0`, zero active tasks, zero active queries,
  `guided_follow_up_enabled=false`.

## Release decision

The implementation and offline business path are complete and deployed, but
the requested rollout gate is not complete. Keep the global guided follow-up
flag off. Any additional real platform request requires fresh, platform-specific
authorization. Tencent Yuanbao and Nano AI still need successful entries; Z.ai
needs an active logged-in account before its first acceptance run. Doubao's
historical success remains valid even though its current account needs login
renewal for any future rerun.

The detailed no-retry live history is maintained in
[`metric-guided-snapshot-acceptance-2026-09-24.md`](metric-guided-snapshot-acceptance-2026-09-24.md).
