#!/usr/bin/env python3
"""Read-only production publishing monitor with a durable, private watermark.

The remote probe returns only whitelisted operational fields and opaque record
tokens. This command prints only fixed enums and bounded counts; it never logs
the SSH payload, database errors, article data, account data, or record IDs.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timedelta
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


STATE_PATH = Path.home() / ".codex/state/geo-publishing-monitor.json"
PLATFORMS = frozenset(
    "baijiahao bilibili csdn douyin douyin_article eastmoney jianshu lieju "
    "netease qiehao smzdm sohu taojianghu topnews toutiao weixin_mp "
    "xiaohongshu yidian zhihu".split()
)
STATUSES = frozenset("pending running failed unknown success".split())
ERRORS = frozenset(
    "- platform_down content_rejected format_repair_exhausted duplicate "
    "submit_result_unknown unknown login_expired banned captcha rate_limit "
    "manual_review_failed".split()
)
STAGES = frozenset(
    "- public_home login_challenge account_selection editor_load_timeout "
    "title_control_missing title_input_unconfirmed "
    "new_note_nonempty editor_rebuilt "
    "image_toolbar_missing image_upload_timeout image_source_temporary "
    "image_identity_unconfirmed media_write_unconfirmed publish_control_missing "
    "image_toolbar_ambiguous image_toolbar_unavailable "
    "editor_prepare editor_navigation title_input cover_media body_editor body_media "
    "post_body_fields publish_control body_write draft_save draft_reload body_verified "
    "zhihu_blank_probe zhihu_draft_clear_select zhihu_draft_clear_delete "
    "zhihu_draft_clear_verify "
    "jianshu_initial_identity jianshu_receipt_unbound jianshu_route_mismatch "
    "jianshu_editor_unready jianshu_editor_nonempty "
    "baijia_blank_root baijia_reload_navigation baijia_title_missing baijia_route_unconfirmed baijia_editor_layout_unconfirmed baijia_body_readback baijia_body_format "
    "baijia_body_source_empty baijia_body_render_unconfirmed baijia_body_image_rewrite_unconfirmed "
    "baijia_body_clipboard_dispatch_unconfirmed baijia_body_clipboard_focus_unconfirmed "
    "baijia_body_clipboard_permission_unconfirmed baijia_body_clipboard_write_unconfirmed "
    "baijia_body_clipboard_key_unconfirmed "
    "baijia_body_clipboard_event_unconfirmed baijia_body_ueditor_dispatch_unconfirmed "
    "baijia_body_model_unavailable baijia_body_clipboard_unapproved baijia_body_save_unconfirmed "
    "baijia_body_server_save_contract_unconfirmed baijia_body_server_cover_mismatch "
    "baijia_body_server_cover_unverified baijia_body_model_wait_timeout "
    "baijia_model_frame_ambiguous baijia_model_body_ambiguous baijia_model_probe_unavailable baijia_model_ue_missing baijia_model_v2_absent_all_stages baijia_model_v2_absent_after_title baijia_model_v2_absent_after_refresh baijia_model_v2_absent_after_cover baijia_model_v2_absent_before_body baijia_model_lifecycle_unconfirmed baijia_model_child_v2_only baijia_model_parent_v2_late baijia_model_child_probe_unavailable baijia_model_api_missing baijia_model_legacy_only baijia_model_v2_unbound "
    "baijia_subject_observer_missing baijia_subject_evidence_missing baijia_subject_mismatch "
    "baijia_subject_settings_unconfirmed baijia_subject_author_changed baijia_subject_editor_author_unconfirmed "
    "baijia_subject_editor_author_initial_request_missing baijia_subject_editor_author_initial_response_missing "
    "baijia_subject_editor_author_initial_response_unbound baijia_subject_editor_author_initial_response_rejected "
    "baijia_subject_editor_author_initial_route_changed baijia_subject_editor_author_initial_unconfirmed "
    "baijia_subject_editor_author_settings_name_mismatch baijia_subject_editor_author_settings_author_changed "
    "baijia_subject_editor_author_settings_route_changed baijia_subject_editor_author_settings_lost "
    "baijia_subject_editor_author_settings_unconfirmed "
    "baijia_subject_editor_author_refresh_request_missing baijia_subject_editor_author_refresh_response_missing "
    "baijia_subject_editor_author_refresh_response_unbound baijia_subject_editor_author_refresh_response_rejected "
    "baijia_subject_editor_author_refresh_name_mismatch baijia_subject_editor_author_refresh_route_changed "
    "baijia_subject_editor_author_refresh_unconfirmed "
    "baijia_subject_prewrite_required baijia_subject_editor_refresh_failed baijia_subject_binding_unacknowledged "
    "baijia_subject_settings_route_unconfirmed baijia_subject_settings_route_changed baijia_subject_settings_profile_missing baijia_subject_settings_profile_invalid baijia_subject_settings_dom_unconfirmed baijia_subject_settings_author_mismatch baijia_subject_settings_unavailable "
    "baijia_subject_request_missing baijia_subject_response_missing "
    "baijia_subject_response_invalid baijia_subject_name_mismatch "
    "baijia_subject_response_http_invalid baijia_subject_response_unreadable "
    "baijia_subject_response_author_missing baijia_subject_response_uid_route_changed "
    "baijia_subject_response_uid_corp_mode baijia_subject_response_uid_mode_other "
    "baijia_subject_response_uid_missing baijia_subject_response_uid_type "
    "baijia_subject_response_uid_shape baijia_subject_response_uid_unconfirmed "
    "baijia_subject_uid_missing_probe_unavailable "
    "baijia_subject_uid_missing_auth_absent "
    "baijia_subject_response_uid_missing_auth_absent "
    "baijia_subject_response_profile_route_changed "
    "baijia_subject_response_profile_editor_ambiguous "
    "baijia_subject_response_profile_page_mismatch "
    "baijia_subject_response_profile_missing "
    "baijia_subject_response_profile_author_changed "
    "baijia_subject_response_profile_author_mismatch "
    "baijia_subject_response_profile_author_mismatch_candidate_missing "
    "baijia_subject_response_profile_author_mismatch_candidate_ambiguous "
    "baijia_subject_response_profile_author_mismatch_candidate_type "
    "baijia_subject_response_profile_author_mismatch_candidate_shape "
    "baijia_subject_response_profile_author_mismatch_candidate_changed "
    "baijia_subject_response_profile_author_mismatch_candidate_single "
    "baijia_subject_response_profile_author_mismatch_candidate_stable "
    "baijia_subject_response_profile_candidate_missing "
    "baijia_subject_response_profile_candidate_ambiguous "
    "baijia_subject_response_profile_candidate_type "
    "baijia_subject_response_profile_candidate_shape "
    "baijia_subject_response_profile_candidate_changed "
    "baijia_subject_response_profile_candidate_single_user_id "
    "baijia_subject_response_profile_candidate_single_uid "
    "baijia_subject_response_profile_candidate_single_id "
    "baijia_subject_response_profile_candidate_single_nested_user_id "
    "baijia_subject_response_profile_candidate_single_nested_uid "
    "baijia_subject_response_profile_candidate_single_nested_id "
    "baijia_subject_response_profile_candidate_stable_user_id "
    "baijia_subject_response_profile_candidate_stable_uid "
    "baijia_subject_response_profile_candidate_stable_id "
    "baijia_subject_response_profile_candidate_stable_nested_user_id "
    "baijia_subject_response_profile_candidate_stable_nested_uid "
    "baijia_subject_response_profile_candidate_stable_nested_id "
    "baijia_subject_uid_missing_probe_invalid "
    "baijia_subject_uid_missing_probe_rejected "
    "baijia_subject_route_unconfirmed baijia_subject_account_mode_unconfirmed "
    "baijia_subject_account_mode_corp baijia_subject_account_mode_missing "
    "baijia_subject_account_mode_other "
    "baijia_subject_uid_missing baijia_subject_uid_type "
    "baijia_subject_uid_shape baijia_subject_uid_unconfirmed "
    "baijia_subject_uid_changed "
    "baijia_subject_payload_invalid baijia_subject_page_changed "
    "baijia_subject_profile_proxy_present baijia_subject_profile_proxy_unconfirmed "
    "baijia_subject_profile_candidate_missing baijia_subject_profile_candidate_ambiguous "
    "baijia_subject_profile_candidate_type baijia_subject_profile_candidate_shape "
    "baijia_subject_profile_candidate_changed "
    "baijia_subject_profile_candidate_stable_user_id baijia_subject_profile_candidate_stable_uid "
    "baijia_subject_profile_candidate_stable_id baijia_subject_profile_candidate_stable_nested_user_id "
    "baijia_subject_profile_candidate_stable_nested_uid baijia_subject_profile_candidate_stable_nested_id "
    "toutiao_write_dispatch toutiao_dom_readback toutiao_image_readback "
    "bilibili_editor_target_mismatch bilibili_paste_unaccepted bilibili_body_readback "
    "toutiao_body_route_changed toutiao_body_marker_missing toutiao_paste_unaccepted "
    "toutiao_image_commit_confirm toutiao_image_commit_overlay "
    "toutiao_image_commit_node toutiao_image_commit_identity "
    "toutiao_cover_entry toutiao_cover_not_requested toutiao_cover_radio "
    "toutiao_cover_entry_cleanup toutiao_cover_existing_thumbnail "
    "toutiao_cover_overlay_present "
    "toutiao_cover_drawer_open toutiao_cover_file_input "
    "toutiao_cover_file_dispatch toutiao_cover_upload_ack "
    "toutiao_cover_commit toutiao_cover_recheck "
    "toutiao_cover_recheck_group toutiao_cover_recheck_group_missing "
    "toutiao_cover_recheck_group_multiple toutiao_cover_recheck_group_hidden "
    "toutiao_cover_recheck_group_probe toutiao_cover_recheck_label "
    "toutiao_cover_recheck_click toutiao_cover_recheck_readback "
    "toutiao_cover_confirm_overlay_invalid toutiao_cover_confirm_preview_changed "
    "toutiao_cover_confirm_button_missing toutiao_cover_confirm_button_ambiguous "
    "toutiao_cover_confirm_button_disabled toutiao_cover_confirm_click_unconfirmed "
    "toutiao_cover_confirm_overlay_not_closed toutiao_cover_confirm_overlay_replaced "
    "toutiao_cover_confirm_overlay_ambiguous "
    "toutiao_cover_thumbnail_missing toutiao_cover_thumbnail_ambiguous "
    "toutiao_cover_thumbnail_mismatch toutiao_cover_thumbnail_unreadable "
    "toutiao_cover_thumbnail_unstable "
    "toutiao_declaration_locator toutiao_declaration_click toutiao_declaration_readback "
    "toutiao_declaration_click_intercepted toutiao_declaration_click_detached "
    "toutiao_declaration_click_disabled toutiao_declaration_click_timeout "
    "toutiao_declaration_click_other "
    "toutiao_form_body "
    "toutiao_editor_guard toutiao_editor_open toutiao_editor_classify "
    "toutiao_editor_route_changed "
    "toutiao_editor_prewrite_toasts "
    "toutiao_editor_prewrite_body "
    "toutiao_editor_prewrite_controls "
    "toutiao_prewrite_account_link toutiao_prewrite_subject_unverified "
    "toutiao_prewrite_subject_mismatch toutiao_prewrite_title_control "
    "toutiao_prewrite_body_control toutiao_prewrite_draft_title "
    "toutiao_prewrite_draft_body "
    "toutiao_editor_subject_bind "
    "toutiao_editor_ready_wait toutiao_notice_recovery "
    "toutiao_draft_recovery toutiao_draft_clear "
    "toutiao_draft_clear_missing toutiao_draft_clear_ambiguous "
    "toutiao_draft_clear_probe toutiao_draft_clear_keys "
    "toutiao_draft_clear_verify toutiao_draft_clear_nonempty "
    "zhihu_readback_marker_unavailable zhihu_readback_error zhihu_readback_empty "
    "zhihu_readback_text_mismatch zhihu_readback_quote_mismatch "
    "zhihu_readback_paragraph_mismatch zhihu_readback_paragraph_merged "
    "zhihu_readback_paragraph_unmarked zhihu_readback_paragraph_empty_omitted "
    "zhihu_readback_structure_mismatch "
    "sohu_body_readback sohu_summary_unverified sohu_declaration_unverified sohu_cover_replacement_unverified "
    "sohu_identity_route sohu_identity_visible sohu_identity_subject sohu_identity_target "
    "sohu_identity_subject_missing sohu_identity_subject_malformed "
    "sohu_identity_subject_invalid_id sohu_identity_subject_invalid_name "
    "sohu_identity_subject_name_mismatch sohu_identity_subject_eval_error "
    "sohu_identity_recovery_nonblank "
    "sohu_identity_target_missing sohu_identity_target_invalid sohu_identity_target_conflict "
    "sohu_identity_hash sohu_title_locator sohu_title_readback "
    "netease_editor_resolve_page netease_editor_resolve_frame netease_editor_absent "
    "netease_prewrite_check netease_editor_clear "
    "netease_second_phase_no_panel netease_second_phase_panel_no_button "
    "netease_second_phase_button_ambiguous netease_second_phase_validation_blocked "
    "yidian_editor_unresolved yidian_editor_missing yidian_clear_unconfirmed "
    "yidian_official_model_unavailable yidian_write_unconfirmed".split()
)
SOHU_NAV_ROUTES = frozenset(
    "unobserved public_home creator_editor creator_management creator_other passport other probe_error".split()
)
SOHU_NAV_STATUSES = frozenset("unobserved none 2xx 3xx 4xx 5xx other probe_error".split())
SOHU_EDITOR_BUCKETS = frozenset("unobserved 0 1 2_plus probe_error".split())
SOHU_ROOT_STATES = frozenset("unobserved no_body empty_body root_empty root_mounted body_mounted probe_error".split())
SOHU_MATRIX_STATES = frozenset(
    "unobserved not_seen seen_empty seen_ambiguous target_missing selected_unconfirmed confirmed probe_error".split()
)
BAIJIA_POST_ROUTES = frozenset(
    "editor clue content_list article other_baijia other probe_error unavailable".split()
)
BAIJIA_POST_REQUEST_STATES = frozenset(
    "none sent_no_response multiple_requests response_non2xx response_2xx request_aborted request_failed unavailable".split()
)
BAIJIA_POST_BUSINESS_STATES = frozenset(
    "none multiple_requests http_failure read_failed unrecognized accepted rejected unavailable".split()
)
BAIJIA_POST_ARTICLE_LINKS = frozenset(
    "absent matched mismatch multiple probe_error unavailable".split()
)
BAIJIA_POST_STATUS_MARKERS = frozenset(
    "published reviewing rejected none multiple probe_error unavailable".split()
)
TOUTIAO_POST_SUBMIT_PHASES = frozenset(
    "none preview confirmation unavailable".split()
)
TOUTIAO_POST_SUBMIT_CONFIRMATION_STATES = frozenset(
    "not_attempted not_seen unique clicked ambiguous changed_after_checkpoint click_unknown probe_error unavailable".split()
)
TOUTIAO_POST_SUBMIT_RECEIPT_POST_IDS = frozenset(
    "none present missing invalid unavailable".split()
)

REMOTE_PROBE = r'''
import datetime, hashlib, json, os, re, subprocess, urllib.request, yaml
from pathlib import Path

base = Path('/beifen/geo')
dsn = yaml.safe_load((base / 'configs/config.yaml').read_text())['database']['dsn']
m = re.fullmatch(r'([^:]+):(.*)@tcp\(([^:]+):(\d+)\)/([^?]+)(?:\?.*)?', dsn)
if m is None:
    raise RuntimeError('database_config_unavailable')
user, password, host, port, database = m.groups()
env = os.environ.copy()
env['MYSQL_PWD'] = password

def query(sql):
    result = subprocess.run(
        ['mysql', '-h', host, '-P', port, '-u', user, '-N', '-B', database, '-e', sql],
        env=env, capture_output=True, text=True, timeout=20,
    )
    if result.returncode:
        raise RuntimeError('database_query_failed')
    return [line.split('\t') for line in result.stdout.splitlines() if line]

gate = json.loads(query("SELECT setting_value FROM system_settings WHERE category='selfmedia' AND setting_key='rollout_gate_config'")[0][0])
gate.pop('meiti', None)
gate_ok = sorted(code for code, value in gate.items() if value.get('phase') == 'manual_open' and value.get('manual_review') is True)

rows = query("SELECT id,platform_code,status,COALESCE(NULLIF(error_code,''),'-'),"
             "DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s'),"
             "DATE_FORMAT(updated_at,'%Y-%m-%d %H:%i:%s'),"
             "COALESCE(NULLIF(executor_revision,''),'-'),"
             "IF(final_submit_started_at IS NULL,0,1),HEX(extra) "
             "FROM publish_records WHERE execution_channel='online' "
             "AND platform_code<>'meiti' AND created_at>='2026-10-23 00:00:00'")
records = {}
for row in rows:
    if len(row) != 9:
        raise RuntimeError('database_row_shape')
    record_id, platform, status, error, created, updated, revision, checkpoint, extra_hex = row
    # mysql -B escapes backslashes in text columns. Hex keeps JSON lossless.
    fields = json.loads(bytes.fromhex(extra_hex).decode('utf-8') if extra_hex else '{}')
    if fields.get('acceptance'):
        continue
    diagnostic = fields.get('pre_submit_diagnostic') or {}
    post_diagnostic = fields.get('post_submit_diagnostic') or {}
    sohu_navigation = diagnostic.get('sohu_navigation') or {}
    verification = fields.get('verification') or {}
    token = hashlib.sha256((record_id + ':' + created).encode()).hexdigest()[:24]
    records[token] = {
        'platform': platform, 'status': status, 'error': error,
        'stage': diagnostic.get('failure_substage') or diagnostic.get('stage') or '-',
        'created': created, 'updated': updated, 'revision': revision,
        'checkpoint': checkpoint == '1',
        'manual': bool(fields.get('manual_review')),
        'auto': status == 'success' and checkpoint == '1' and not fields.get('manual_review')
                and fields.get('submission_receipt') == 'post_submit_navigation'
                and fields.get('navigation_page_source') == 'same_tab',
        'verification': verification.get('stage') or '-',
        'word_sync': diagnostic.get('word_sync_state') or '-',
        'frame_bucket': diagnostic.get('frame_count_bucket') or '-',
        'sohu_direct_route': sohu_navigation.get('direct_route') or '-',
        'sohu_direct_status': sohu_navigation.get('direct_status') or '-',
        'sohu_management_route': sohu_navigation.get('management_route') or '-',
        'sohu_management_status': sohu_navigation.get('management_status') or '-',
        'sohu_matrix_state': sohu_navigation.get('matrix_state') or '-',
        'sohu_account_binding': sohu_navigation.get('account_binding') or '-',
        'sohu_entry_candidates': sohu_navigation.get('entry_candidates') or '-',
        'sohu_after_click_route': sohu_navigation.get('after_click_route') or '-',
        'sohu_new_editor_tabs': sohu_navigation.get('new_editor_tabs') or '-',
        'sohu_title_candidates': sohu_navigation.get('title_candidates') or '-',
        'sohu_body_editors': sohu_navigation.get('body_editors') or '-',
        'sohu_direct_root_state': sohu_navigation.get('direct_root_state') or '-',
        'sohu_direct_frame_count': sohu_navigation.get('direct_frame_count') or '-',
        'sohu_direct_title_candidates': sohu_navigation.get('direct_title_candidates') or '-',
        'sohu_direct_entry_candidates': sohu_navigation.get('direct_entry_candidates') or '-',
        'sohu_management_root_state': sohu_navigation.get('management_root_state') or '-',
        'sohu_management_frame_count': sohu_navigation.get('management_frame_count') or '-',
        'sohu_management_title_candidates': sohu_navigation.get('management_title_candidates') or '-',
        'sohu_management_entry_candidates': sohu_navigation.get('management_entry_candidates') or '-',
        'baijia_route': post_diagnostic.get('baijia_route') or '-',
        'baijia_request_state': post_diagnostic.get('baijia_request_state') or '-',
        'baijia_business_state': post_diagnostic.get('baijia_business_state') or '-',
        'baijia_article_link': post_diagnostic.get('baijia_article_link') or '-',
        'baijia_status_marker': post_diagnostic.get('baijia_status_marker') or '-',
        'toutiao_submit_phase': post_diagnostic.get('submit_phase') or '-',
        'toutiao_confirmation_state': post_diagnostic.get('confirmation_state') or '-',
        'toutiao_receipt_post_id': post_diagnostic.get('receipt_post_id') or '-',
    }

health = {}
process_ids = {}
for name, port, path, process in [('go', 8300, '/api/v1/health', 'geo-server'),
                                  ('py', 8230, '/healthz', 'geo-pybrowser')]:
    response = subprocess.run(['curl', '-sS', '-o', '/dev/null', '-w', '%{http_code}',
                               f'http://127.0.0.1:{port}{path}'],
                              capture_output=True, text=True, timeout=5)
    pids = subprocess.run(['pgrep', '-x', process], capture_output=True, text=True)
    process_ids[name] = pids.stdout.splitlines()
    health[name] = {'http': response.stdout.strip(), 'processes': len(pids.stdout.splitlines())}

files = {}
for name, path in [('go', base / 'geo-server'),
                   ('py', base / 'storage/pybrowser/geo-pybrowser/geo-pybrowser'),
                   ('archive', base / 'dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz')]:
    digest = hashlib.sha256()
    with path.open('rb') as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b''):
            digest.update(chunk)
    files[name] = {'mtime': int(path.stat().st_mtime), 'size': path.stat().st_size,
                   'sha256': digest.hexdigest()}
running_hashes = {}
for name, path in [('go', base / 'geo-server'),
                   ('py', base / 'storage/pybrowser/geo-pybrowser/geo-pybrowser')]:
    pids = process_ids[name]
    if len(pids) != 1:
        continue
    running_path = Path('/proc') / pids[0] / 'exe'
    try:
        if os.path.samefile(running_path, path):
            running_hashes[name] = files[name]['sha256']
        else:
            digest = hashlib.sha256()
            with running_path.open('rb') as stream:
                for chunk in iter(lambda: stream.read(1024 * 1024), b''):
                    digest.update(chunk)
            running_hashes[name] = digest.hexdigest()
    except OSError:
        pass
current_revision = ('g' + running_hashes['go'][:16] + 'p' + running_hashes['py'][:16]
                    if set(running_hashes) == {'go', 'py'} else '-')
manifest = (base / 'RELEASE-MANIFEST.txt').read_text()
source = re.search(r'^source_commit=([0-9a-f]{40})$', manifest, re.M)
declared = dict(re.findall(r'^(geo_server_sha256|pybrowser_executable_sha256|pybrowser_archive_sha256)=([0-9a-f]{64})$',
                           manifest, re.M))
try:
    with urllib.request.urlopen('http://127.0.0.1:8300/api/v1/version', timeout=5) as response:
        running_commit = json.load(response).get('commit', '')
except Exception:
    running_commit = ''
if not source:
    manifest_state = 'invalid'
elif not re.fullmatch(r'[0-9a-f]{40}', running_commit):
    manifest_state = 'version_unavailable'
elif running_commit != source.group(1):
    manifest_state = 'commit_mismatch'
elif len(declared) != 3:
    manifest_state = 'source_only'
elif all(declared[key] == files[name]['sha256'] for key, name in (
        ('geo_server_sha256', 'go'), ('pybrowser_executable_sha256', 'py'),
        ('pybrowser_archive_sha256', 'archive'))):
    manifest_state = 'match'
else:
    manifest_state = 'hash_mismatch'
print(json.dumps({'time': datetime.datetime.now().isoformat(timespec='seconds'),
                  'gate_count': len(gate), 'gate_ok': gate_ok,
                  'records': records, 'health': health, 'files': files,
                  'manifest_state': manifest_state, 'current_revision': current_revision},
                 separators=(',', ':')))
'''


def bounded(value: int) -> int:
    return min(max(value, 0), 999)


def checked_record(raw: dict) -> dict:
    value = dict(raw)
    if value["platform"] not in PLATFORMS or value["status"] not in STATUSES:
        raise ValueError("unexpected_record_enum")
    for key, allowed in (("error", ERRORS), ("stage", STAGES)):
        if value[key] not in allowed:
            value[key] = "-"
    if value["verification"] not in {"-", "waiting_for_adapter", "auto_checking", "manual_required"}:
        value["verification"] = "-"
    if value.get("word_sync", "-") not in {"-", "aligned", "low", "unobserved"}:
        value["word_sync"] = "-"
    if value.get("frame_bucket", "-") not in {"-", "0", "1", "2_plus", "unobserved"} or value["platform"] != "netease":
        value["frame_bucket"] = "-"
    for key, allowed in (
        ("sohu_direct_route", SOHU_NAV_ROUTES),
        ("sohu_management_route", SOHU_NAV_ROUTES),
        ("sohu_direct_status", SOHU_NAV_STATUSES),
        ("sohu_management_status", SOHU_NAV_STATUSES),
        ("sohu_matrix_state", SOHU_MATRIX_STATES),
        ("sohu_account_binding", frozenset({"unverified"})),
        ("sohu_entry_candidates", SOHU_EDITOR_BUCKETS),
        ("sohu_after_click_route", SOHU_NAV_ROUTES),
        ("sohu_new_editor_tabs", SOHU_EDITOR_BUCKETS),
        ("sohu_title_candidates", SOHU_EDITOR_BUCKETS),
        ("sohu_body_editors", SOHU_EDITOR_BUCKETS),
        ("sohu_direct_root_state", SOHU_ROOT_STATES),
        ("sohu_direct_frame_count", SOHU_EDITOR_BUCKETS),
        ("sohu_direct_title_candidates", SOHU_EDITOR_BUCKETS),
        ("sohu_direct_entry_candidates", SOHU_EDITOR_BUCKETS),
        ("sohu_management_root_state", SOHU_ROOT_STATES),
        ("sohu_management_frame_count", SOHU_EDITOR_BUCKETS),
        ("sohu_management_title_candidates", SOHU_EDITOR_BUCKETS),
        ("sohu_management_entry_candidates", SOHU_EDITOR_BUCKETS),
    ):
        if value.get(key, "-") not in allowed or value["platform"] != "sohu":
            value[key] = "-"
    for key, allowed in (
        ("baijia_route", BAIJIA_POST_ROUTES),
        ("baijia_request_state", BAIJIA_POST_REQUEST_STATES),
        ("baijia_business_state", BAIJIA_POST_BUSINESS_STATES),
        ("baijia_article_link", BAIJIA_POST_ARTICLE_LINKS),
        ("baijia_status_marker", BAIJIA_POST_STATUS_MARKERS),
    ):
        if value.get(key, "-") not in allowed or value["platform"] != "baijiahao":
            value[key] = "-"
    for key, allowed in (
        ("toutiao_submit_phase", TOUTIAO_POST_SUBMIT_PHASES),
        ("toutiao_confirmation_state", TOUTIAO_POST_SUBMIT_CONFIRMATION_STATES),
        ("toutiao_receipt_post_id", TOUTIAO_POST_SUBMIT_RECEIPT_POST_IDS),
    ):
        if value.get(key, "-") not in allowed or value["platform"] not in {"toutiao", "bilibili"}:
            value[key] = "-"
    if not isinstance(value["auto"], bool) or not isinstance(value["manual"], bool):
        raise ValueError("invalid_record_flags")
    if value["revision"] != "-" and not re.fullmatch(r"g[0-9a-f]{16}p[0-9a-f]{16}", value["revision"]):
        value["revision"] = "-"
    for key in ("created", "updated"):
        if not re.fullmatch(r"\d{4}-\d\d-\d\d \d\d:\d\d:\d\d", value[key]):
            raise ValueError("invalid_record_timestamp")
    return value


def probe(host: str) -> dict:
    result = subprocess.run(
        ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", host, "python3 -"],
        input=REMOTE_PROBE, text=True, capture_output=True, timeout=60,
    )
    if result.returncode:
        raise RuntimeError("remote_probe_failed")
    raw = json.loads(result.stdout)
    raw["records"] = {token: checked_record(record) for token, record in raw["records"].items()}
    if set(raw["gate_ok"]) - PLATFORMS:
        raise ValueError("unexpected_gate_enum")
    if raw["manifest_state"] not in {
        "invalid", "version_unavailable", "commit_mismatch", "source_only", "match", "hash_mismatch"
    }:
        raise ValueError("unexpected_manifest_state")
    if raw["current_revision"] != "-" and not re.fullmatch(
        r"g[0-9a-f]{16}p[0-9a-f]{16}", raw["current_revision"]
    ):
        raise ValueError("unexpected_current_revision")
    return raw


def save_state(path: Path, state: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, name = tempfile.mkstemp(prefix=".geo-publishing-", dir=path.parent)
    try:
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            json.dump(state, stream, ensure_ascii=False, separators=(",", ":"))
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, path)
    finally:
        if os.path.exists(name):
            os.unlink(name)


def summarize(current: dict, previous: dict | None) -> tuple[dict, dict]:
    records = current["records"]
    old = (previous or {}).get("records", {})
    now = current["time"]
    cutoff = (datetime.fromisoformat(now) - timedelta(hours=24)).isoformat(sep=" ")
    totals = {status: 0 for status in ("failed", "unknown", "success")}
    recent = totals.copy()
    auto = manual = 0
    covered = set()
    faults: dict[str, int] = {}
    newly_observed_faults = dict((previous or {}).get("newly_observed_faults", {}))
    newly_observed_faults = {
        token: value for token, value in newly_observed_faults.items()
        if value["created"] >= cutoff and token in records
    }
    new_faults: dict[str, int] = {}
    fresh_faults: dict[str, int] = {}
    new_results = {status: 0 for status in totals}
    new_auto_success = 0
    new_manual_success = 0
    new_unclassified_success = 0
    version_groups = {
        key: {"total": 0, "automatic_success": 0, "manual_success": 0,
              "failed": 0, "unknown": 0, "platforms": set()}
        for key in ("current", "other_recorded", "unattributed")
    }
    changed = 0
    for token, record in records.items():
        status = record["status"]
        if status in totals:
            totals[status] += 1
            covered.add(record["platform"])
            if record["created"] >= cutoff:
                recent[status] += 1
        group = ("unattributed" if record["revision"] == "-" else
                 "current" if record["revision"] == current["current_revision"] else
                 "other_recorded")
        bucket = version_groups[group]
        bucket["total"] += 1
        bucket["platforms"].add(record["platform"])
        if status in ("failed", "unknown"):
            bucket[status] += 1
        if record["auto"]:
            bucket["automatic_success"] += 1
        elif status == "success" and record["manual"]:
            bucket["manual_success"] += 1
        if record["auto"]:
            auto += 1
        elif status == "success" and record["manual"]:
            manual += 1
        prior = old.get(token)
        if prior is None and status in new_results:
            new_results[status] += 1
        elif prior is not None and any(prior.get(key, "-") != record.get(key, "-") for key in
                                       ("status", "error", "stage", "verification", "auto", "manual",
                                        "sohu_direct_route", "sohu_direct_status", "sohu_management_route",
                                        "sohu_management_status", "sohu_matrix_state", "sohu_account_binding",
                                        "sohu_entry_candidates", "sohu_after_click_route", "sohu_new_editor_tabs",
                                        "sohu_title_candidates", "sohu_body_editors",
                                        "sohu_direct_root_state",
                                        "sohu_direct_frame_count",
                                        "sohu_direct_title_candidates",
                                        "sohu_direct_entry_candidates",
                                        "sohu_management_root_state",
                                        "sohu_management_frame_count",
                                        "sohu_management_title_candidates",
                                        "sohu_management_entry_candidates",
                                        "baijia_route",
                                        "baijia_request_state",
                                        "baijia_business_state",
                                        "baijia_article_link",
                                        "baijia_status_marker")):
            changed += 1
        if previous is not None and status == "success" and (prior is None or prior["status"] != "success"):
            if record["auto"]:
                new_auto_success += 1
            elif record["manual"]:
                new_manual_success += 1
            else:
                new_unclassified_success += 1
        if status == "failed" and record["error"] not in ("-", "duplicate"):
            key = ":".join((record["platform"], record["error"], record["stage"]))
            faults[key] = faults.get(key, 0) + 1
            if (previous is not None and (prior is None or prior["status"] != "failed")
                    and record["created"] >= cutoff):
                newly_observed_faults[token] = {"key": key, "created": record["created"]}
                fresh_faults[key] = fresh_faults.get(key, 0) + 1
    for item in newly_observed_faults.values():
        new_faults[item["key"]] = new_faults.get(item["key"], 0) + 1
    alerted = dict((previous or {}).get("alerted_fault_counts", {}))
    actionable = []
    if previous is not None:
        for key, count in sorted(faults.items()):
            prior_alert = alerted.get(key, 0)
            if fresh_faults.get(key, 0) and (
                (count >= 3 and prior_alert == 0)
                or (new_faults.get(key, 0) >= 2 and count - prior_alert >= 2)
            ):
                platform, error, stage = key.split(":")
                actionable.append({"platform": platform, "error": error, "stage": stage,
                                   "total": bounded(count), "new_24h": bounded(new_faults[key])})
                alerted[key] = count
    healthy = (current["health"]["go"] == {"http": "200", "processes": 1}
               and current["health"]["py"] == {"http": "200", "processes": 1})
    gate_healthy = current["gate_count"] == len(PLATFORMS) and set(current["gate_ok"]) == PLATFORMS
    files = current["files"]
    old_health = (previous or {}).get("healthy")
    old_gate = (previous or {}).get("gate_healthy")
    binary_change = previous is not None and files != previous.get("files")
    manifest_change = previous is not None and current["manifest_state"] != previous.get("manifest_state")
    removed = len(set(old) - set(records))
    notify = (previous is not None and
              (new_auto_success > 0 or new_manual_success > 0 or new_unclassified_success > 0
               or new_results["unknown"] > 0
               or changed > 0
               or bool(actionable) or healthy != old_health or gate_healthy != old_gate
               or binary_change or manifest_change or removed > 0))
    report = {
        "decision": "notify" if notify else "quiet",
        "healthy": healthy, "gate_healthy": gate_healthy,
        "binary_change": binary_change, "manifest_state": current["manifest_state"],
        "total": {key: bounded(value) for key, value in totals.items()},
        "recent_24h": {key: bounded(value) for key, value in recent.items()},
        "automatic_success": bounded(auto), "manual_success": bounded(manual),
        "unknown_waiting_adapter": bounded(sum(
            record["status"] == "unknown" and record["verification"] == "waiting_for_adapter"
            for record in records.values())),
        "netease_frame_count_buckets": {
            bucket: bounded(sum(record["platform"] == "netease" and record["status"] == "failed"
                                and record.get("frame_bucket") == bucket for record in records.values()))
            for bucket in ("0", "1", "2_plus", "unobserved")
        },
        "coverage": bounded(len(covered)), "revision_missing": bounded(sum(
            record["revision"] == "-" for record in records.values())),
        "version_groups": {
            name: {key: bounded(value) for key, value in group.items() if key != "platforms"}
            | {"coverage": bounded(len(group["platforms"]))}
            for name, group in version_groups.items()
        },
        "new_result": {key: bounded(value) for key, value in new_results.items()},
        "new_automatic_success": bounded(new_auto_success),
        "new_manual_success": bounded(new_manual_success),
        "new_unclassified_success": bounded(new_unclassified_success),
        "status_changes": bounded(changed), "removed_records": bounded(removed),
        "actionable_faults": actionable[:19],
    }
    state = {"schema": 1, "observed_at": now, "records": records,
             "alerted_fault_counts": alerted, "healthy": healthy,
             "newly_observed_faults": newly_observed_faults,
             "gate_healthy": gate_healthy, "files": files,
             "manifest_state": current["manifest_state"],
             "watermark_created": max((r["created"] for r in records.values()), default=""),
             "watermark_updated": max((r["updated"] for r in records.values()), default="")}
    return report, state


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", default="geo")
    parser.add_argument("--state", type=Path, default=STATE_PATH)
    args = parser.parse_args()
    try:
        previous = json.loads(args.state.read_text()) if args.state.exists() else None
        report, state = summarize(probe(args.host), previous)
        save_state(args.state, state)
    except Exception:
        print('{"decision":"notify","error":"monitor_unavailable"}')
        return 1
    print(json.dumps(report, separators=(",", ":")))
    return 0


if __name__ == "__main__":
    sys.exit(main())
