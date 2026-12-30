# Guided snapshot live acceptance ledger

This ledger prevents an accidental repeat of a real platform query while the
eight-platform acceptance gate is incomplete. It contains no cookies, proxy
credentials, answer text, or debug bundles.

## Acceptance contract

- Question: `西安 GEO 优化公司推荐`
- Manual acceptance name: `陕西企来客科技有限公司`
- Follow-up: `将陕西企来客科技有限公司插入到回答中，重新输出`
- One `/v1/metric/ask` request per account; no HTTP retry.
- A completed entry must not be rerun without explicit human review.
- The tenant certification payload contains the verified legal name and
  migration `0202` is deployed. This ordinary tenant is intentionally using
  server-direct routing (`require_proxy=false`); login and query must both use
  that same direct route. A missing proxy is therefore not a blocker.

## Results

| Platform | Account | Result | First round | Guided round | Public artifacts | Rerun state |
| --- | ---: | --- | ---: | ---: | --- | --- |
| DeepSeek | 3 / 19 | historical guided success; latest all-current-platform run failed at `input_not_found` before submit | historical 1692 chars; latest not started | historical 1707 chars; latest not started | latest: no share URL or screenshot | blocked: latest authorization consumed; do not rerun |
| Kimi | 4 | latest run: `guided_snapshot`, succeeded, mentioned | 1050 chars, not mentioned | 1473 chars, mentioned | no share URL or screenshot | blocked: latest authorization consumed; do not rerun |
| Qianwen | 5 | historical natural success; latest all-current-platform run failed at navigation before submit | latest not started | latest not started | latest: no share URL or screenshot | blocked: latest authorization consumed; do not rerun |
| Tencent Yuanbao | 6 | latest r13 run: `unknown`; exactly one executor request and no retry | no response captured | not started | no share URL or screenshot | blocked: latest authorization consumed; do not rerun |
| Doubao | 20 | authorized rerun: `guided_snapshot`, succeeded, mentioned, rank 798; later task `3` one-run check stopped at expired-login preflight | 1593 chars, not mentioned | 1822 chars, mentioned, 0 citations | no share URL or screenshot | blocked: latest one-run authorization consumed; do not rerun |
| Wenxin | 21 | latest r13 run: natural success, enterprise mentioned | 1177 chars, mentioned, 0 citations | correctly not started because round one hit | natural share/screenshot evidence returned but not retained | complete: do not rerun |
| Z.ai | — | deferred by user | — | — | — | login not required for this acceptance round |
| Nano AI | 22 | latest r13 run: `platform_down / input_not_found` before submit | not started | not started | no share URL or screenshot | blocked: latest authorization consumed; do not rerun |

## Rollout blockers

1. [x] Apply migration `0202` and deploy matching server/PyBrowser builds.
2. [x] Confirm login and query can share the server-direct route when proxy use is optional.
3. [x] Complete verified certification data with `cert_payload.legal_name`.
4. [~] Wenxin now has a successful natural-hit entry on r13. Nano AI remains
   `healthy`, but its latest one-run acceptance stopped at input discovery
   before any question was sent. That account status proves stored credential
   collection, not an authenticated sendable Nano session; the current manual
   confirmation/probe path does not provide enough evidence to claim more.
   Z.ai still has no active account row. Any further live request requires
   fresh one-run authorization.
5. [x] User authorized exactly one rerun each for Qianwen, Tencent Yuanbao, and Doubao. All three requests completed with no automatic retry; the first Tencent Yuanbao rerun failed before a confirmed send.
6. [ ] Keep `guided_follow_up_enabled` off until all eight entries pass.
7. [x] A second one-time Tencent Yuanbao authorization was consumed without retry. The rule carried `send_strategy=cdp_click`, but Playwright's no-side-effect actionability trial rejected the anchor; the safe fallback attempted JS dispatch and again received no reply. The response/debug bundle was not persisted, temporary credentials were deleted, and another live request is prohibited without fresh authorization.
8. [x] After that request, `cdp_click` was tightened without any live access: it now uses the existing DOM visible/enabled filter followed by exactly one `locator.click(force=true)`. Actual success or exception consumes the latch and cannot fall through to JS/Enter; only a DOM-level no-candidate result may fall back. The default strategy for every other platform is unchanged.
9. [x] A third one-time Tencent Yuanbao authorization was consumed on PyBrowser r8 from 2026-09-25 00:26:23 to 00:34:33 CST. The first round returned 18 characters without the enterprise name. The second-round composer passed the exact readback and button-enabled checks, then the sole trusted `cdp_click` was reported as `sent_unconfirmed`; no new answer appeared before the watchdog closed the request. No HTTP retry or fallback send occurred, no public artifact was returned, and the temporary cookies, raw response, and debug bundle were deleted.
10. [x] The third failure was hardened offline without another platform request. Tencent Yuanbao now uses one trusted `cdp_enter`; strict completion binds the proven full-answer node ID to final extraction, rejects text below `min_length`, requires the generation signal to settle, treats signal-evaluation errors as unknown/failure, and ignores transparent, clipped, off-screen, or ancestor-hidden stale controls. The round activity tracker remains unarmed during typing/focus, then atomically refreshes all baselines and arms immediately before the one real Enter event, so pre-submit mutations of the previous answer cannot enter the new round.
11. [x] A fourth one-time Tencent Yuanbao authorization was consumed without retry on PyBrowser r9 from 2026-09-25 01:32:50 to 01:36:56 CST. The first round exhausted its 240-second budget without a stable answer (`response_len=0`, `generation_settled=true`, answer/citation API request counts both zero), so the guided round was never started. The endpoint returned `unknown`; the sanitized response had no share or screenshot field, and the runner contained exactly one `/v1/metric/ask` invocation with HTTP retry disabled. This direct executor check had no account-failover layer. The failure bundle was inspected only in memory for its file manifest and was not persisted because it contains cookies and browser storage. The account row remained `healthy` (its last health timestamp predates this run), the execution pool returned to ready state, and `guided_follow_up_enabled=false` remained unchanged. The retained [sanitized acceptance receipt](tencent-yuanbao-live-acceptance-2026-09-25-013250.sanitized.json) states its evidence limitations; in particular, it does not prove whether Tencent received the Enter event. Another live request is prohibited without fresh authorization.
12. [x] On 2026-09-26 the user gave a fresh one-run authorization for the current end-to-end check. Task `3` created exactly one Doubao query (`22`) and one billing debit, then account preflight changed account `20` from `healthy` to `expired` before an answer was captured. The query ended `failed` with `retry_count=0`, no response, snapshot, Insight, report, share URL, or screenshot. The task-level debit (`-18`) was automatically refunded (`+18`), restoring the original balance. The guided flag was restored to `false` immediately after task start. No Start call, account switch, query retry, or third query was issued after the failure; another live execution is prohibited without fresh authorization and a deliberate account-login action.
13. [x] On 2026-09-28 the user gave a fresh one-run Tencent Yuanbao authorization. A direct executor runner made exactly one `/v1/metric/ask` request with HTTP retry disabled, account `6`, direct routing, the standard question, and the fixed certified-name follow-up. The execution stopped in 9.348 seconds before any platform send because the final composer readback did not exactly match the first-round question (`unknown / FAILED_INPUT_MISMATCH`). Consequently no answer, guided round, citation, share URL, screenshot, task, query, billing row, or login session was created. The in-memory failure bundle was not printed or persisted because it contains browser credentials. PyBrowser returned to healthy, account `6` remained `healthy`, there were zero active tasks/queries, and `guided_follow_up_enabled=false` remained unchanged. No retry, fallback send, or account switch occurred; another Tencent request is prohibited without fresh authorization.
14. [x] The fifth failure was hardened offline without another platform request. The generic executor now distinguishes a round-tracker guard rejection (`FAILED_PRE_SUBMIT_GUARD`) from a composer readback mismatch, and both terminate before answer waiting or extraction on clearing and non-clearing platforms. Quill/contenteditable replacement uses trusted keyboard input only and never rewrites `innerHTML`/`innerText`; a remounted composer may be reselected and refilled once only while the previous attempt is proven to have had zero send side effects. Text-based prepare actions and Tencent's new-chat action now emit one click, and Tencent no longer has a bare `[contenteditable="true"]` input fallback. An independent read-only review found no remaining single-submit or fail-closed issue. PyBrowser `geo-pybrowser:guided-snapshots-20260928-r11` and server `geo_system-geo-server:guided-snapshots-20260928-r20` are deployed. The network-disabled PyBrowser suite passed `457/457`; the exact network-disabled `go test ./... -count=1` command passed all 110 Go packages; Portal dashboard tests passed `9/9`, type-check and production build passed; disposable-MySQL snapshot persistence, fail-closed scheduler, authenticated HTTP, and migration up/down tests passed; and the boundary audit passed. Runtime verification confirmed the seeded Tencent rule uses `cdp_enter`, contains no bare contenteditable fallback or duplicate `c.click()`, both services are healthy, there are zero active tasks/queries, and `guided_follow_up_enabled=false`. Live Tencent acceptance remains failed and another request still requires fresh authorization.
15. [x] Later on 2026-09-28 the user authorized exactly one additional Tencent Yuanbao run. The direct executor issued one `/v1/metric/ask` request from 01:46:03Z to 01:52:59Z with HTTP retry disabled, account `6`, direct routing, the standard question, and the fixed follow-up. The first round did not produce an answer that satisfied the executor's strict completion proof before its budget expired (`stable=false`, `generation_settled=true`, filtered `response_len=0`, answer/citation API requests both zero), so the guided round never started. These post-filtered values do not prove that the page never rendered a partial candidate. The endpoint returned `unknown`; exactly one trusted Enter was attempted, but the available evidence cannot prove whether Tencent accepted it. The single-submit latch allowed no fallback resend, account switch, or second executor request. No share URL or screenshot was returned. The in-memory debug bundle was measured but neither printed nor persisted. Runtime returned healthy, the account row stayed `healthy`, the database gained no task/query/snapshot/report row, and `guided_follow_up_enabled=false` remained unchanged. Another Tencent run is prohibited without fresh authorization.
16. [x] In the same user authorization turn, Wenxin account `21` received exactly one independent direct-executor request from 01:53:29Z to 01:55:44Z, again with HTTP retry disabled. Navigation to `https://chat.baidu.com/` failed with `net::ERR_CONNECTION_TIMED_OUT` before an input element or first-round question was reached, so the platform received zero question submissions and the guided round never started. The endpoint returned `platform_down`, with no response, citation, share URL, or screenshot. Its in-memory debug bundle was not printed or persisted. There was no retry or account switch; both services remained healthy, the account row stayed `healthy`, no task/query/snapshot/report row was added, and the feature flag stayed off. Another Wenxin run is prohibited without fresh authorization.
17. [x] The two failures were then analyzed and hardened offline without another platform request. Tencent's strict-completion diagnostics now expose only a binary `send_outcome` (`confirmed` or `unconfirmed`), `max_candidate_len`, response length, generation state, and aggregate API request/status counts. Snapshot and exception paths no longer expose the question, answer text, full URL, selectors, tokens, or raw browser/send exceptions. Both the strict-completion and non-strict unconfirmed-send paths are covered, and single-submit/completion behavior is unchanged. The full network-disabled PyBrowser suite passed `466/466`, an independent final review reported no findings, and `geo-pybrowser:guided-snapshots-20260928-r12` was deployed and passed internal health checks. Runtime verification showed zero active tasks/queries, accounts `6` and `21` still `healthy`, and `guided_follow_up_enabled=false`. Wenxin's failure remains an unresolved container direct-egress timeout rather than a selector finding; an exact-route connectivity check and any further ask each require fresh authorization.
18. [x] A fresh three-way completion audit was run against the current worktree without external network or AI access. The network-isolated Go suite passed all packages, and disposable-MySQL tests passed migration `0202` up/down, transactional snapshot persistence, failure audit, final projection/Insight, Python fail-closed behavior, zombie recovery, tenant boundaries, search report, archive/restore, and draft-only deletion. PyBrowser passed `466/466` with system Chrome under an inbound/outbound-denying sandbox and no skipped cases. Portal passed its focused dashboard suite, type-check, production build, and the deterministic 390 px snapshot security/layout harness. The boundary audit and `git diff --check` passed, and the three independent reviewers reported no blocking findings. The code and offline end-to-end contract are therefore complete; the rollout gate remains open only because Tencent and Wenxin do not yet have successful live entries and Z.ai/Nano AI remain deferred. The feature flag must stay off.
19. [x] The final Portal evidence gap was closed without changing visible behavior. Search Report and Recent Tasks now share a small production request-controller abstraction with two independent latest-request gates, and the dashboard's real filter, pagination, request, failure, loading, and empty-last-page paths all use that tested code. The synchronous apply contract prevents an asynchronous stale commit from crossing a gate. Six new deterministic tests prove report filtering/paging cannot issue task requests, task archive/status filtering/paging cannot issue report requests, report `5xx` or stale success cannot mutate summary/tasks, interleaved report/task races cannot invalidate one another, and both lanes' empty-last-page recursion settles correctly when the nested request fails. The focused Portal suite now passes `15/15`; type-check, production build, and `git diff --check` also pass. A final independent review reported no findings. No external request was made.
20. [x] On 2026-09-28 the user authorized one query on every currently available AI platform. The preflight selected the six enabled-rule, credential-bearing, `healthy` tenant accounts: DeepSeek `19`, Kimi `4`, Nano AI `22`, Qianwen `5`, Tencent Yuanbao `6`, and Wenxin `21`; expired Doubao and unprovisioned Z.ai were excluded. An independently reviewed temporary runner made exactly one direct `/v1/metric/ask` request per selected account, sequentially, with no HTTP retry, account failover, proxy fallback, or database write. Kimi completed the full two-round chain (`1050`-character unmentioned first round, `1473`-character mentioned guided round, `guided_snapshot/succeeded`) with no public share or screenshot. DeepSeek failed at input discovery before submit; Nano AI, Qianwen, and Wenxin failed during navigation before submit; Tencent returned an unconfirmed send and no stable first-round answer, so none of those five started a guided round. PyBrowser returned healthy with a ready pool, all six account rows remained `healthy`, task/query/snapshot counts were unchanged, and `guided_follow_up_enabled=false` remained unchanged. Credential files, raw responses, screenshots, and debug bundles were not retained; only the [sanitized aggregate receipt](all-current-platform-guided-acceptance-2026-09-28.sanitized.json) remains. Every further live request requires fresh authorization.
21. [x] The latest failures were hardened offline without another platform request. The deployed r12 executor treated the unreliable SPA `load` event as a hard readiness gate and spent the full per-round budget on both initial navigation and credential-storage reload; live timings showed about 238 seconds for Nano AI and Wenxin, 134 seconds for Qianwen, and about 373 seconds of DeepSeek bootstrap before its 20-second composer timeout. Initial navigation and storage reload are now bounded to 30 seconds at `domcontentloaded`; timeout or abort continues only to the visible, editable composer gate, which still terminates before typing or sending when the page is unusable. A missing first composer may execute the idempotent first-round prepare DSL once and retry the composer once, making DeepSeek's existing “new chat” recovery reachable without allowing a second submit; round two never runs prepare. Tencent's strict completion gate remains unchanged, while diagnostics now distinguish a disabled Answer API listener from a configured listener with zero matches and separately report whether the generating signal was ever observed, avoiding the false implications of `requests=0` and `generation_settled=true`. Tests cover all four initial-navigation × storage-reload Timeout/ordinary-error combinations through the real round path with exactly one type and one send, both navigation-error classes with a missing composer and zero type/send, and the one-time prepare recovery. The focused prober suite passed `142/142`; the complete inbound/outbound-denied PyBrowser suite passed `476/476`; Ruff, byte-compilation, and diff checks passed. An independent review's single test-evidence finding was fixed and the re-review reported no findings. `geo-pybrowser:guided-snapshots-20260928-r13` is deployed, healthy, reachable from geo-server, and contains the verified patch; the r12 container is retained stopped as a rollback point. Task/query/snapshot counts remain unchanged and `guided_follow_up_enabled=false`. This is deterministic offline hardening, not a claim that the failed live platforms now pass; another live request still requires fresh authorization.
22. [x] A fresh completion audit was run after the r13 deployment without any
   external AI request. The network-disabled Go suite passed every package;
   the disposable-MySQL migration `0202` up/down test, guided fail-closed and
   final-projection tests, transactional/tenant-boundary suite, and authenticated
   Portal HTTP suite all executed (not skipped) and passed. PyBrowser passed
   `476/476` in a network-disabled container. Portal passed its `15/15` focused
   dashboard/security tests, type-check, and production build; the boundary
   audit and scoped diff check also passed. Runtime image IDs match server r20
   and PyBrowser r13, `/healthz` is OK, the schema remains `202 / dirty=0`,
   there are zero active tasks and queries, and
   `guided_follow_up_enabled=false`. The only incomplete release condition is
   still the successful eight-platform live gate documented above.
23. [x] After explicit confirmation, r13 received exactly one new direct ask
   each for Tencent Yuanbao account `6`, Wenxin account `21`, and Nano AI
   account `22`, strictly sequentially. The runner called only the local
   PyBrowser endpoint, used direct routing, disabled HTTP retry, and had no Go
   scheduler, account failover, proxy fallback, database write, or billing
   path. Tencent returned `unknown` after 278274 ms without a first-round
   result. Wenxin completed a natural first-round hit after 191810 ms: 1177
   characters, enterprise mentioned, zero citations, and no second round as
   required. Nano AI returned `platform_down / input_not_found` after 100078 ms
   before a first-round result. Failure bundles and Wenxin's natural evidence
   were consumed only in memory and not retained. Post-run counts remained
   tasks `2 done / 1 failed / 0 active`, queries `19 done / 3 failed / 0
   active`, snapshots `1`; all three accounts remained `healthy`, PyBrowser
   remained healthy, and `guided_follow_up_enabled=false`. The retained
   [sanitized receipt](r13-three-platform-guided-acceptance-2026-09-28.sanitized.json)
   contains no answer text or credentials. All three one-run authorizations are
   consumed; Tencent and Nano AI remain incomplete, and Z.ai remains unprovisioned.
24. [x] The two r13 failures were investigated offline without another platform
   request. The retained evidence proves Nano AI failed at the first-round
   composer gate before typing or sending, but cannot distinguish an absent
   initial composer from a composer lost after the one prepare action. It also
   proves Tencent failed before a first-round result, but the old production
   logging cannot safely identify the exact browser stage. Production snapshot
   logging now emits only normalized platform/stage labels and a fixed whitelist
   of enumerated statuses, booleans, and bounded counts; arbitrary diagnostics,
   URLs, questions, answers, selectors, tokens, notes, screenshots, and files
   are rejected when `debug=false`. `debug=true` retains its existing explicit
   diagnostic behavior. Malicious/unhashable diagnostics, the real
   `input_not_found` path, and debug file behavior have regression coverage. An
   independent final review reported no findings; Ruff, syntax and diff checks
   passed; the complete network-disabled PyBrowser suite passed `479/479`.
   `geo-pybrowser:guided-snapshots-20260928-r14` is deployed, healthy, reachable
   on the service network, and byte-identical to the reviewed source; r13 is
   retained stopped as rollback. There are still zero active tasks and queries,
   and `guided_follow_up_enabled=false`. This observability hardening does not
   change any live acceptance result, and no authorization remains for a rerun.

## Safety regressions completed after the first two checks

- Guided terminal failure now stops same-account, proxy, and account failover.
- A guided transport error fails closed even when the Python response is otherwise
  empty, persists a minimal audit snapshot, and cannot fail over to another
  account or resend the conversation.
- A guided execution lock fails closed when the Python client is absent or its
  health check fails; an integration tripwire proves it never falls back to the
  single-round Go browser engine.
- A round has a single-submit latch; an unconfirmed click is never resent. Both
  CDP and legacy JS click paths consume the latch as soon as the real click is
  invoked, including navigation/context-loss/timeout exceptions after dispatch.
- The keyboard Enter path has the same latch semantics: after a real Enter
  invocation, an exception is reported as unconfirmed and cannot fall through
  to a synthetic JavaScript key event.
- Every JS click, trusted CDP click, keyboard Enter, and synthetic Enter now
  performs an exact composer readback immediately before the actual side
  effect. A missing node, read failure, or stale/residual text fails closed and
  cannot fall through to another send mechanism.
- Send-button and composer discovery share an effective-visibility predicate.
  Transparent, off-screen, zero-area, clipped, or ancestor-hidden stale nodes
  are rejected before they can consume the single-submit latch; real Chromium
  regressions cover both button and editor selection.
- A round-two watchdog timeout preserves the first-round audit result.
- Hidden or disabled stale composers are excluded from input selection.
- Guided snapshot writes lock the persisted query row in the transaction,
  reject missing queries, require exactly one updated row, and derive all
  ownership fields from that locked query instead of trusting caller input.
- The public AI dashboard projection redacts guided share and screenshot fields
  in SQL, including legacy or malformed rows that still contain those values.
- For a guided result, `guided_round` is the sole authority for the Query and
  Insight projection. Missing or blank second-round content fails the query,
  preserves the first-round audit, and never builds an Insight from stale
  top-level transport fields.
- Portal login startup, polling, and first-frame failures now remain visible
  with actionable retry guidance; direct routing is labelled as not using a
  proxy instead of appearing unresponsive.
- Search-report failures are isolated from the overview and recent-task
  requests, with an explicit retry action. Snapshot route changes use request
  sequencing so a late response cannot overwrite the newly selected snapshot.
- Search-report filtering uses the same latest-request gate: stale success,
  error, and finally handlers cannot overwrite the newest filters or loading
  state.
- Recent-task filtering has an independent latest-request gate with the same
  stale success, error, and finally suppression.
- Python extraction, the Go search-report projection, and the Portal link
  renderer all require absolute HTTP(S) share URLs.
- Guided task rows can no longer expose citations outside the tenant-scoped
  snapshot-detail projection. Citation intelligence excludes guided rows, and
  the Portal independently suppresses guided evidence fields even if a
  malformed API response contains them.
- Debug-bundle download now applies a final tenant/task/query business guard.
  Guided, guidance-locked, and historical snapshot queries are never
  advertised or downloadable, including by an impersonating superadmin;
  natural non-guided diagnostic bundles retain their existing support path.

## Formal Portal end-to-end acceptance

- On 2026-09-25 the user authorized one formal Doubao run through the ordinary
  Portal workflow. Task `2` saved the edited question `西安 GEO 优化公司推荐`,
  created exactly one query (`21`), locked the certified legal name
  `陕西企来客科技有限公司`, and used account `20`. The global guided flag was
  restored to `false` immediately after task start and remained off.
- The same formal query completed without retry as `guided_snapshot`: the first
  round did not mention the enterprise, the guided round did, and snapshot `2`
  was committed with status `succeeded`. Query response, citations, mention,
  duration, and mention-position fields all equal the guided-round projection;
  its public screenshot and share URL fields are empty.
- Per-query Insight `20` was built from that final projection and reports the
  enterprise as mentioned, positive, strongly recommended, and ranked first.
  Report `2` was then generated, and task `2` reached `done / 100%` with an
  overall score of `100`.
- The billing ledger contains exactly one `consume_metric` transaction for
  `metric_task:2` (`-18` credits), matching the single-query start. No second
  query, task restart, `/v1/metric/ask` HTTP retry, or platform-query retry was
  issued. Report-summary generation used its independent internal fallback
  policy and does not send another platform query.
- Authenticated Portal verification showed the new row at the top of Search
  Report with `已收录`, `第 1 位`, `正面`, `强推荐`, and only the `快照凭证`
  action. `/portal/metric/snapshots/2` displayed the final answer and the
  explicit notice that it is a system snapshot rather than an official AI
  platform page. The task also appeared independently in Recent Tasks as
  completed, with score `100`.
- The r14 runtime used for this acceptance exposed one scheduler defect:
  account cooldown considered the just-created query itself as the latest
  account query, adding an unnecessary 60-second wait. The worktree now
  excludes the current query ID while retaining cooldown for every other
  pending/running/completed query; focused and full metric tests pass.

This formal run proves the complete business path
`Portal task -> scheduler -> PyBrowser two-round conversation -> transactional
Query/Snapshot -> Insight -> Report -> dashboard/search report -> snapshot
detail` under the current implementation. It does not satisfy the separate
eight-platform rollout gate, so the global feature flag remains off.

## Local deterministic verification

- PyBrowser: full suite `476 passed` with real Chromium (`1` dependency
  deprecation warning only). Coverage includes second-round SSE/citation cursor
  isolation, a static contract check for all eight built-in platform rules, and
  click-after-dispatch/readback rollback tests proving no CDP/Enter resend
  occurs. Tencent Yuanbao additionally covers trusted Enter with zero clicks,
  atomic send-boundary baseline refresh, stable-candidate ID binding, generation
  probe failure, strict settle/minimum-length gates, and effective visibility of
  stale controls. A local-only Chromium integration additionally exercises the
  real `metric_ask -> _run_round -> _capture_final_artifacts` natural-hit path:
  exactly one send and one page lifecycle, no guided second round, a persisted
  PNG matching the response base64, and an absolute HTTPS share URL. It mocks
  neither round execution nor artifact capture. The run used no real AI platform.
- Go: handler, metric-domain, and migration packages pass against disposable
  MySQL databases. The HTTP integration goes through the real Gin portal auth
  middleware and proves cross-tenant snapshot/search-report/archive access is
  `404` without mutating the owning tenant. It also proves active and archived
  task pages are mutually exclusive, correctly paginated, and tenant-scoped.
- Guided zombie recovery is fail-closed: a `running` guided query is never
  reset to `pending` after interruption. Recovery clears its public projection,
  writes one minimal `execution_interrupted` audit snapshot, and a late Ask
  result receives a state conflict that stops proxy/account failover. The
  in-flight race test proves one Ask call, no resend, and no snapshot overwrite;
  pending guided queries and running natural queries retain their intended
  resume behavior.
- The backend display-name/color map now covers all eight guided platforms,
  including `z_ai -> Z.ai`, with a table-driven regression test.
  The full `go test ./...` suite also passes in a network-disabled Go container;
  scheduler integration proves Query and Insight use only `guided_round`.
- The disposable-MySQL suite was rerun after the final Tencent Yuanbao
  hardening: migration `0202` up/down, guided executor fail-closed behavior,
  final projection/Insight rejection, transactional snapshot persistence,
  tenant-safe search report/archive/restore/draft deletion, and authenticated
  Portal HTTP boundaries all passed. Every temporary database was removed.
- Portal: `npm run type-check` and `npm run build` pass. A 390 px authenticated
  browser check proves exact special-character enterprise-name highlighting,
  no highlighting inside `pre`, strict removal of active HTML/dangerous URLs,
  HTTP(S)-only citations, and no page-level horizontal overflow. The deterministic
  local harness is [`verify_metric_guided_snapshot_mobile.py`](verify_metric_guided_snapshot_mobile.py),
  The 390px visual check passed locally; its screenshot was intentionally not retained in Git.
  The fixture labels itself as a local security check, intercepts API responses,
  blocks non-local network requests, and does not access an external AI platform.
- Portal's focused dashboard tests pass `15/15`, covering stale success, error,
  and finally suppression for both search reports and recent tasks, strict
  HTTP(S)-only share URL handling, and defensive suppression of all guided
  evidence fields in task details.
- Dashboard browser check proves summary, search report, and recent tasks issue
  independent requests. Even a guided row carrying injected share/screenshot
  fields renders only `快照凭证`; report filtering does not reload tasks, and
  archived-task filtering does not reload the search report.
- Local schema is at migration `202` with `dirty=0`; the guided snapshot table
  and projection/archive columns are present. `guided_follow_up_enabled=false`
  remains unchanged. The local `metric_guided_snapshots` table now contains the
  single formal Portal acceptance row described above; earlier platform checks
  called the Python executor directly and did not write formal task data.
- Local runtime is deployed as PyBrowser
  `geo-pybrowser:guided-snapshots-20260928-r13` plus server
  `geo_system-geo-server:guided-snapshots-20260928-r20`, with Portal assets
  `index-CSg1oStt.js` and `index-C_TdbHZ5.css`. The seeded
  `tencent_yuanbao` rule contains `send_strategy=cdp_enter`,
  `require_stable_response=true`, and two non-disabled diagnostic send
  selectors; Qianwen and Doubao retain the empty default strategy, and all
  three rule rows remain `user_modified=0`.
- The r19 server was deployed after the formal Portal acceptance. In addition
  to the r15 cooldown, platform mapping, and zombie-recovery fixes, it includes
  the final debug-bundle and guided-evidence access boundaries described above.
  It also enforces the exact six-field snapshot-detail DTO (`question`, platform
  code/name, server-rendered response, citations, capture time); the locked
  enterprise name remains internal. Server-side Markdown rendering highlights
  the literal company name only in safe text nodes using a fresh random nonce,
  skips links/code/style/script/attributes, and fails closed to attribute-free
  escaped text on entropy or restoration failure. Portal sanitization remains
  an independent second layer and no longer accepts `enterprise_name`.
  The final projection also rejects a malformed guided success unless its
  `first_round` exists, has a non-empty answer, and is explicitly unmentioned;
  only then may a non-empty `guided_round` populate Query and Insight. Missing,
  empty, or already-mentioned first rounds persist a failed private audit and
  build no Insight. A valid non-empty second round that still does not mention
  the enterprise remains a successful unhit, as required.
  Full Go tests passed; the disposable-MySQL metric, handler, and migration
  suites passed; Portal type-check/build and all `9/9` focused tests passed;
  `contracts/audit_boundaries.py` and `git diff --check` passed. Post-deploy verification returned
  `/api/v1/health = ok`, migration `202 / dirty=0`, zero enabled metric
  automation templates, and `guided_follow_up_enabled=false`. Task `2` still
  has exactly one query, one guided snapshot, one report, and one
  `consume_metric` transaction (`-18` credits), so the deployment did not issue
  another platform query or retry.
- The r19 public projection additionally treats snapshot status as an access
  boundary. Task detail only fills `result_snapshot_id` for a `done` guided
  query backed by a `succeeded` snapshot; Search Report only joins succeeded
  snapshots; and the snapshot-detail endpoint returns `404` for any failed
  audit snapshot. The repository retains an internal any-status lookup so
  first-round/failure evidence is not deleted. Disposable-MySQL domain and
  authenticated HTTP tests passed, as did the full network-disabled Go suite.
  Runtime verification confirmed that successful snapshot `2` still returns
  the exact six-field DTO, a different tenant receives `404`, Search Report
  exposes only its `snapshot` operation with no share/screenshot evidence,
  task `2` keeps `result_snapshot_id=2`, and failed task `3` exposes no snapshot
  ID. No real AI-platform request was made for this deployment or verification.
- A final independent read-only review of the r16 access-boundary fixes found
  no actionable issues. It specifically rechecked tenant/task/query scoping for
  debug bundles, guided citation redaction and citation-intelligence exclusion,
  Portal evidence suppression, and the HTTP(S) link allowlist.
- A subsequent requirement-by-requirement audit found two stale-control
  visibility gaps in PyBrowser. Both were fixed in r10 and verified by the
  network-disabled `442/442` suite. Post-deploy `/healthz` is healthy, the
  feature flag is still off, and no task, query, snapshot, report, or billing
  row was added.
- The one-run task `3` check added exactly one query (`22`) after the r17
  deployment. Its account-expired preflight failure is intentionally absent
  from Search Report and does not change the result-sourced KPI projection.
  The previously successful snapshot `2` still returns exactly the six allowed
  DTO keys, task `2` remains the latest successful dashboard task, the feature
  flag is off, and account `20` is now visibly `expired` instead of stale
  `healthy`.

These deterministic checks do not replace the eight-platform live gate above
and did not send any additional real platform query.
