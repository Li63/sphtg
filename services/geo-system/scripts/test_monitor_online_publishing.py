import unittest

from monitor_online_publishing import checked_record, summarize


def record(status="failed", *, created="2026-10-26 10:00:00"):
    return {
        "platform": "sohu", "status": status, "error": "platform_down",
        "stage": "public_home", "created": created, "updated": created,
        "revision": "-", "checkpoint": False, "manual": False,
        "auto": False, "verification": "-",
    }


def snapshot(records):
    return {
        "time": "2026-10-26T11:00:00", "records": records,
        "gate_count": 19,
        "gate_ok": "baijiahao bilibili csdn douyin douyin_article eastmoney jianshu lieju "
                   "netease qiehao smzdm sohu taojianghu topnews toutiao weixin_mp "
                   "xiaohongshu yidian zhihu".split(),
        "health": {"go": {"http": "200", "processes": 1},
                   "py": {"http": "200", "processes": 1}},
        "files": {"go": {"mtime": 1}, "py": {"mtime": 3}, "archive": {"mtime": 2}},
        "manifest_state": "source_only",
        "current_revision": "-",
    }


class MonitorTests(unittest.TestCase):
    def test_bilibili_post_submit_diagnostic_preserves_only_allowed_fields(self):
        fields = {
            "toutiao_submit_phase": "confirmation", "toutiao_confirmation_state": "clicked",
            "toutiao_receipt_post_id": "present",
        }
        for platform in ("bilibili", "toutiao", "zhihu"):
            clean = checked_record(record("unknown") | {"platform": platform} | fields)
            for key, value in fields.items():
                self.assertEqual(clean[key], "-" if platform == "zhihu" else value)
        invalid = checked_record(record("unknown") | {"platform": "bilibili"} | dict.fromkeys(fields, "private"))
        for key in fields:
            self.assertEqual(invalid[key], "-")

    def test_fault_alert_requires_new_evidence_and_is_not_repeated(self):
        first, state = summarize(snapshot({"a": record(), "b": record()}), None)
        self.assertEqual(first["decision"], "quiet")
        report, state = summarize(snapshot({"a": record(), "b": record(), "c": record()}), state)
        self.assertEqual(report["decision"], "notify")
        self.assertEqual(report["actionable_faults"][0]["total"], 3)
        self.assertEqual(report["actionable_faults"][0]["new_24h"], 1)
        report, _ = summarize(snapshot({"a": record(), "b": record(), "c": record()}), state)
        self.assertEqual(report["decision"], "quiet")
        self.assertEqual(report["actionable_faults"], [])

    def test_unknown_and_status_transition_notify(self):
        _, state = summarize(snapshot({}), None)
        report, state = summarize(snapshot({"a": record("unknown")}), state)
        self.assertEqual(report["decision"], "notify")
        self.assertEqual(report["new_result"]["unknown"], 1)
        report, _ = summarize(snapshot({"a": record("success")}), state)
        self.assertEqual(report["status_changes"], 1)
        self.assertEqual(report["decision"], "notify")

    def test_two_new_faults_across_monitor_runs_notify_once(self):
        _, state = summarize(snapshot({}), None)
        first, state = summarize(snapshot({"a": record()}), state)
        self.assertEqual(first["decision"], "quiet")
        second, state = summarize(snapshot({"a": record(), "b": record()}), state)
        self.assertEqual(second["decision"], "notify")
        self.assertEqual(second["actionable_faults"][0]["new_24h"], 2)
        unchanged, _ = summarize(snapshot({"a": record(), "b": record()}), state)
        self.assertEqual(unchanged["decision"], "quiet")

    def test_bilibili_body_substages_are_fixed(self):
        for stage in (
            "bilibili_editor_target_mismatch", "bilibili_paste_unaccepted", "bilibili_body_readback",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "bilibili", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "bilibili", "stage": "bilibili_body_private_text",
        })["stage"], "-")

    def test_toutiao_click_categories_are_fixed(self):
        for stage in (
            "toutiao_declaration_click_intercepted",
            "toutiao_declaration_click_detached",
            "toutiao_declaration_click_disabled",
            "toutiao_declaration_click_timeout",
            "toutiao_declaration_click_other",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "toutiao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "toutiao", "stage": "toutiao_declaration_click_secret",
        })["stage"], "-")

    def test_toutiao_cover_recheck_categories_are_fixed(self):
        for category in ("group", "label", "click", "readback"):
            stage = f"toutiao_cover_recheck_{category}"
            self.assertEqual(checked_record(record() | {
                "platform": "toutiao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "toutiao", "stage": "toutiao_cover_recheck_secret",
        })["stage"], "-")

    def test_baijiahao_body_readback_stage_is_fixed(self):
        self.assertEqual(checked_record(record() | {
            "platform": "baijiahao", "stage": "baijia_body_readback",
        })["stage"], "baijia_body_readback")
        self.assertEqual(checked_record(record() | {
            "platform": "baijiahao", "stage": "baijia_body_readback_private_text",
        })["stage"], "-")

    def test_baijiahao_model_failure_categories_are_fixed(self):
        for stage in (
            "baijia_model_frame_ambiguous",
            "baijia_model_body_ambiguous",
            "baijia_model_probe_unavailable",
            "baijia_model_ue_missing",
            "baijia_model_api_missing",
            "baijia_model_legacy_only",
            "baijia_model_v2_unbound",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "baijiahao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "baijiahao", "stage": "baijia_model_private_text",
        })["stage"], "-")

    def test_baijiahao_uid_failure_categories_are_fixed(self):
        for stage in (
            "baijia_subject_uid_missing",
            "baijia_subject_uid_type",
            "baijia_subject_uid_shape",
            "baijia_subject_uid_changed",
            "baijia_subject_response_uid_missing_auth_absent",
            "baijia_subject_response_profile_route_changed",
            "baijia_subject_response_profile_editor_ambiguous",
            "baijia_subject_response_profile_page_mismatch",
            "baijia_subject_response_profile_missing",
            "baijia_subject_response_profile_candidate_single_uid",
            "baijia_subject_name_mismatch",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "baijiahao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "baijiahao", "stage": "baijia_subject_uid_secret",
        })["stage"], "-")

    def test_sohu_failure_substages_are_fixed(self):
        for stage in (
            "sohu_body_readback",
            "sohu_declaration_unverified",
            "sohu_summary_unverified",
            "sohu_cover_replacement_unverified",
        ):
            self.assertEqual(checked_record(record() | {"stage": stage})["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "stage": "sohu_body_readback_private_text",
        })["stage"], "-")

    def test_toutiao_unstable_cover_substage_is_fixed(self):
        self.assertEqual(checked_record(record() | {
            "platform": "toutiao", "stage": "toutiao_cover_thumbnail_unstable",
        })["stage"], "toutiao_cover_thumbnail_unstable")

    def test_toutiao_image_commit_substages_are_fixed(self):
        for stage in (
            "toutiao_image_commit_confirm", "toutiao_image_commit_overlay",
            "toutiao_image_commit_node", "toutiao_image_commit_identity",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "toutiao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "toutiao", "stage": "toutiao_image_commit_private_text",
        })["stage"], "-")

    def test_unexpected_diagnostic_text_is_dropped(self):
        raw = record()
        raw["stage"] = "private editor text"
        raw["error"] = "private error"
        clean = checked_record(raw)
        self.assertEqual(clean["stage"], "-")
        self.assertEqual(clean["error"], "-")

    def test_zhihu_clear_stage_and_manual_failure_are_fixed_enums(self):
        raw = record()
        raw.update(platform="zhihu", stage="zhihu_draft_clear_verify", error="manual_review_failed")
        clean = checked_record(raw)
        self.assertEqual(clean["stage"], "zhihu_draft_clear_verify")
        self.assertEqual(clean["error"], "manual_review_failed")
        for stage in (
            "zhihu_readback_quote_mismatch", "zhihu_readback_paragraph_mismatch",
            "zhihu_readback_paragraph_merged", "zhihu_readback_paragraph_unmarked",
            "zhihu_readback_paragraph_empty_omitted",
        ):
            raw["stage"] = stage
            self.assertEqual(checked_record(raw)["stage"], stage)

    def test_editor_failure_stages_emit_only_fixed_bounded_faults(self):
        _, state = summarize(snapshot({}), None)
        rows = {}
        for index in range(1001):
            raw = record()
            raw.update(platform="zhihu", error="format_repair_exhausted", stage="zhihu_readback_empty")
            rows[str(index)] = checked_record(raw)
        report, _ = summarize(snapshot(rows), state)
        self.assertEqual(report["actionable_faults"], [{
            "platform": "zhihu", "error": "format_repair_exhausted",
            "stage": "zhihu_readback_empty", "total": 999, "new_24h": 999,
        }])
        for stage in (
            "toutiao_editor_open", "toutiao_notice_recovery", "toutiao_draft_clear",
            "toutiao_draft_clear_missing", "toutiao_draft_clear_ambiguous",
            "toutiao_draft_clear_probe", "toutiao_draft_clear_keys",
            "toutiao_draft_clear_verify", "toutiao_draft_clear_nonempty",
        ):
            raw = record()
            raw.update(platform="toutiao", stage=stage)
            self.assertEqual(checked_record(raw)["stage"], stage)

    def test_netease_frame_count_bucket_is_bounded_in_monitor_output(self):
        rows = {}
        for index, bucket in enumerate(("0", "1", "2_plus", "unobserved")):
            raw = record()
            raw.update(platform="netease", frame_bucket=bucket)
            rows[str(index)] = checked_record(raw)
        bad = record()
        bad.update(platform="netease", frame_bucket="https://private.example/frame")
        self.assertEqual(checked_record(bad)["frame_bucket"], "-")
        other = record()
        other.update(platform="sohu", frame_bucket="1")
        self.assertEqual(checked_record(other)["frame_bucket"], "-")
        report, _ = summarize(snapshot(rows), None)
        self.assertEqual(report["netease_frame_count_buckets"], {
            "0": 1, "1": 1, "2_plus": 1, "unobserved": 1,
        })

    def test_sohu_navigation_accepts_only_fixed_categories(self):
        raw = record()
        raw.update(sohu_direct_route="public_home", sohu_direct_status="2xx",
                   sohu_management_route="creator_management", sohu_management_status="3xx",
                   sohu_matrix_state="not_seen", sohu_account_binding="unverified")
        clean = checked_record(raw)
        self.assertEqual(clean["sohu_direct_route"], "public_home")
        self.assertEqual(clean["sohu_matrix_state"], "not_seen")
        raw["sohu_management_route"] = "https://private.invalid/account"
        raw["sohu_account_binding"] = "verified"
        clean = checked_record(raw)
        self.assertEqual(clean["sohu_management_route"], "-")
        self.assertEqual(clean["sohu_account_binding"], "-")
        raw["platform"] = "zhihu"
        self.assertEqual(checked_record(raw)["sohu_direct_route"], "-")

    def test_automatic_and_manual_success_are_reported_separately(self):
        _, state = summarize(snapshot({}), None)
        automatic = record("success")
        automatic["auto"] = True
        automatic["checkpoint"] = True
        manual = record("success")
        manual["manual"] = True
        report, _ = summarize(snapshot({"a": automatic, "b": manual}), state)
        self.assertEqual(report["new_automatic_success"], 1)
        self.assertEqual(report["new_manual_success"], 1)
        self.assertEqual(report["automatic_success"], 1)
        self.assertEqual(report["manual_success"], 1)

    def test_baijiahao_editor_author_split_substages_are_fixed(self):
        for stage in (
            "baijia_subject_editor_author_initial_request_missing",
            "baijia_subject_editor_author_initial_response_rejected",
            "baijia_subject_editor_author_settings_name_mismatch",
            "baijia_subject_editor_author_settings_lost",
            "baijia_subject_editor_author_refresh_request_missing",
            "baijia_subject_editor_author_refresh_name_mismatch",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "baijiahao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "baijiahao", "stage": "baijia_subject_editor_author_private_name",
        })["stage"], "-")

    def test_toutiao_prewrite_split_substages_are_fixed(self):
        for stage in (
            "toutiao_prewrite_account_link",
            "toutiao_prewrite_subject_unverified",
            "toutiao_prewrite_subject_mismatch",
            "toutiao_prewrite_title_control",
            "toutiao_prewrite_body_control",
            "toutiao_prewrite_draft_title",
            "toutiao_prewrite_draft_body",
        ):
            self.assertEqual(checked_record(record() | {
                "platform": "toutiao", "stage": stage,
            })["stage"], stage)
        self.assertEqual(checked_record(record() | {
            "platform": "toutiao", "stage": "toutiao_prewrite_private_title",
        })["stage"], "-")

    def test_baijiahao_post_submit_diagnostic_accepts_only_fixed_categories(self):
        raw = record("unknown")
        raw.update(
            platform="baijiahao",
            error="submit_result_unknown",
            stage="publish_control",
            checkpoint=True,
            baijia_route="clue",
            baijia_request_state="response_2xx",
            baijia_business_state="accepted",
            baijia_article_link="matched",
            baijia_status_marker="reviewing",
        )
        clean = checked_record(raw)
        self.assertEqual(clean["baijia_route"], "clue")
        self.assertEqual(clean["baijia_request_state"], "response_2xx")
        self.assertEqual(clean["baijia_business_state"], "accepted")
        self.assertEqual(clean["baijia_article_link"], "matched")
        self.assertEqual(clean["baijia_status_marker"], "reviewing")

        _, state = summarize(snapshot({"a": clean}), None)
        updated = dict(clean, baijia_status_marker="published")
        report, _ = summarize(snapshot({"a": updated}), state)
        self.assertEqual(report["status_changes"], 1)

        bad = dict(
            raw,
            baijia_route="https://baijiahao.baidu.com/builder/rc/clue",
            baijia_article_link="1880725322464123451",
            baijia_status_marker="正在审核",
        )
        cleaned_bad = checked_record(bad)
        self.assertEqual(cleaned_bad["baijia_route"], "-")
        self.assertEqual(cleaned_bad["baijia_article_link"], "-")
        self.assertEqual(cleaned_bad["baijia_status_marker"], "-")

        other_platform = dict(raw, platform="toutiao")
        self.assertEqual(checked_record(other_platform)["baijia_route"], "-")


if __name__ == "__main__":
    unittest.main()
