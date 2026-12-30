from types import SimpleNamespace

import pytest

from app.api.publish import (
    _baijia_verified_editor_evidence,
    _direct_write_evidence_is_unread,
    _format_validation_from_success,
    _pre_submit_diagnostic,
    _requires_baijia_subject_binding,
    _sohu_verified_editor_evidence,
    _stable_post_id_from_url,
)
from app.publishers import browserkit as bk
from app.schemas import FormatValidation


def _baijia_verified_validation() -> FormatValidation:
    structure = {"text_length": 28, "paragraph": 2, "image": 1}
    return FormatValidation(
        strategy="ueditor_official",
        capability="rich",
        expected_structure=structure,
        actual_structure=structure.copy(),
        text_coverage=1.0,
        format_preserved=True,
        draft_reloaded=False,
        reason="editor_text_verified",
    )


def test_baijia_official_editor_accepts_exact_pre_submit_readback() -> None:
    assert _baijia_verified_editor_evidence(_baijia_verified_validation())


def test_baijia_trusted_paste_requires_reload_reason_and_exact_structure() -> None:
    proof = _baijia_verified_validation().model_copy(update={
        "strategy": "trusted_html_paste", "reason": "trusted_editor_reload_verified",
        "draft_reloaded": True,
    })
    assert _baijia_verified_editor_evidence(proof)
    assert not _baijia_verified_editor_evidence(
        proof.model_copy(update={"reason": "editor_text_verified"})
    )
    assert not _baijia_verified_editor_evidence(
        proof.model_copy(update={"draft_reloaded": False})
    )
    assert not _baijia_verified_editor_evidence(
        proof.model_copy(update={"actual_structure": {"text_length": 28, "paragraph": 2}})
    )


@pytest.mark.parametrize("version", ["2026-12-06.1", "2026-12-06.2", "2026-12-06.3", "2026-12-06.4", "2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9"])
def test_baijia_stable_rules_require_durable_subject_binding(version: str) -> None:
    assert _requires_baijia_subject_binding("baijiahao", version, False)
    assert not _requires_baijia_subject_binding("baijiahao", version, True)
    assert not _requires_baijia_subject_binding("sohu", version, False)


@pytest.mark.parametrize("change", [
    {"strategy": "clipboard_html"},
    {"capability": "rich_degraded"},
    {"reason": "write_dispatched"},
    {"text_coverage": 0.99},
    {"format_preserved": False},
    {"draft_reloaded": True},
    {"expected_structure": {"text_length": 0}},
    {"actual_structure": {"text_length": 27, "paragraph": 2, "image": 1}},
    {"actual_structure": {"text_length": 28, "paragraph": 2}},
])
def test_baijia_official_editor_rejects_incomplete_readback(change: dict) -> None:
    assert not _baijia_verified_editor_evidence(
        _baijia_verified_validation().model_copy(update=change)
    )


def _sohu_verified_validation() -> FormatValidation:
    return FormatValidation(
        strategy="html_only_paste",
        capability="rich_degraded",
        expected_structure={"text_length": 120, "paragraph": 3, "image": 1},
        actual_structure={"text_length": 120, "paragraph": 1, "image": 1},
        text_coverage=1.0,
        format_preserved=False,
        draft_reloaded=False,
        reason="editor_text_verified",
    )


def test_sohu_editor_accepts_complete_text_and_image_readback() -> None:
    assert _sohu_verified_editor_evidence(_sohu_verified_validation())


@pytest.mark.parametrize("change", [
    {"strategy": "trusted_html_paste"},
    {"capability": "rich"},
    {"reason": "write_dispatched"},
    {"text_coverage": 0.99},
    {"format_preserved": True},
    {"draft_reloaded": True},
    {"expected_structure": {"text_length": 0, "image": 1}},
    {"actual_structure": {"text_length": 119, "paragraph": 1, "image": 1}},
    {"actual_structure": {"text_length": 120, "paragraph": 1, "image": 0}},
])
def test_sohu_editor_rejects_incomplete_or_fabricated_readback(change: dict) -> None:
    assert not _sohu_verified_editor_evidence(
        _sohu_verified_validation().model_copy(update=change)
    )


def test_success_format_evidence_comes_from_real_body_result() -> None:
    expected = bk.StructureSummary(paragraph=2, heading=1, text_length=20)
    actual = bk.StructureSummary(paragraph=2, heading=1, text_length=20)
    publisher = SimpleNamespace(
        _body_write_result=bk.BodyWriteResult(
            strategy="html_only_paste",
            capability="rich",
            expected_structure=expected,
            actual_structure=actual,
            text_coverage=1.0,
            format_preserved=True,
            draft_reloaded=True,
            reason="validated",
        )
    )

    evidence = _format_validation_from_success(publisher, "toutiao")

    assert evidence is not None
    assert evidence.strategy == "html_only_paste"
    assert evidence.expected_structure["paragraph"] == 2
    assert evidence.actual_structure["heading"] == 1
    assert evidence.text_coverage == 1.0
    assert evidence.format_preserved is True
    assert evidence.draft_reloaded is True


def test_success_without_body_result_has_no_evidence() -> None:
    assert _format_validation_from_success(SimpleNamespace(), "toutiao") is None


def test_direct_write_rejects_nonzero_readback_counts() -> None:
    result = bk.BodyWriteResult(
        strategy="html_only_paste",
        capability="rich_degraded",
        expected_structure=bk.StructureSummary(text_length=20),
        actual_structure=bk.StructureSummary(text_length=1),
        text_coverage=0.0,
        dispatched=True,
        reason="write_dispatched",
    )
    validation = _format_validation_from_success(
        SimpleNamespace(_body_write_result=result), "sohu"
    )
    assert validation is not None
    assert not _direct_write_evidence_is_unread(validation)


def test_pre_submit_diagnostic_keeps_only_enums_and_structure_counts() -> None:
    trace = bk.PreSubmitTrace(stage="draft_reload", navigated_after_save=True)
    trace.attempts.append(bk.BodyWriteAttempt(
        strategy="html_only_paste",
        terminal_stage="draft_reload",
        error_type="TimeoutError",
        expected_structure=bk.StructureSummary(text_length=12, heading=2),
        actual_structure=bk.StructureSummary(text_length=0),
        save_receipt=True,
        draft_reloaded=False,
    ))
    trace.attempts.append(bk.BodyWriteAttempt(
        strategy="https://private.example/body",
        terminal_stage="invalid stage",
        error_type="CustomError",
    ))

    diagnostic = _pre_submit_diagnostic(trace).model_dump()

    assert diagnostic["attempts"][0]["expected_structure"]["heading"] == 2
    assert diagnostic["attempts"][0]["save_receipt"] is True
    assert diagnostic["attempts"][0]["draft_reloaded"] is False
    assert diagnostic["attempts"][1]["strategy"] == "unknown"
    assert diagnostic["attempts"][1]["error_type"] == "OtherError"
    assert diagnostic["attempts"][1]["terminal_stage"] == "render"
    assert "private.example" not in str(diagnostic)


def test_baijia_editor_shape_crosses_only_fixed_categories() -> None:
    trace = bk.PreSubmitTrace(stage="body_editor")
    shape = {key: "unobserved" for key in bk.BAIJIA_EDITOR_SHAPE_FIELDS}
    shape.update({
        "route_query": "type_news", "edui_count": "1", "iframe_count": "1",
        "body_count": "1", "body_writable": "yes", "top_other_editables": "1",
        "parent_ue": "absent", "parent_v2": "absent", "child_ue": "absent",
        "child_v2": "absent", "bound_instances": "0", "page_errors": "0",
    })
    trace.baijia_editor_shape = shape
    diagnostic = _pre_submit_diagnostic(trace)
    assert diagnostic.baijia_editor_shape is not None
    assert diagnostic.baijia_editor_shape.body_writable == "yes"
    trace.baijia_editor_shape["route_query"] = "https://private.invalid/token"
    assert _pre_submit_diagnostic(trace).baijia_editor_shape is None
    trace.baijia_editor_shape = dict(shape, route_query="type_news", page_errors="9999")
    assert _pre_submit_diagnostic(trace).baijia_editor_shape is None


def test_sohu_navigation_diagnostic_keeps_only_fixed_categories() -> None:
    trace = bk.PreSubmitTrace(stage="editor_navigation")
    trace.sohu_navigation = bk.SohuNavigationTrace(
        direct_route="public_home", direct_status="2xx",
        management_route="public_home", management_status="2xx",
        matrix_state="not_seen",
    )
    diagnostic = _pre_submit_diagnostic(trace)
    assert diagnostic.sohu_navigation is not None
    assert diagnostic.sohu_navigation.management_route == "public_home"
    trace.sohu_navigation.management_route = "https://private.invalid/token"
    assert _pre_submit_diagnostic(trace).sohu_navigation is None
    trace.sohu_navigation.management_route = "public_home"
    trace.sohu_navigation.account_binding = "verified"
    assert _pre_submit_diagnostic(trace).sohu_navigation is None


def test_sohu_matrix_confirmation_is_not_erased_by_later_absence() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_sohu_matrix_state("confirmed")
        bk.mark_sohu_matrix_state("not_seen")
        assert trace.sohu_navigation is not None
        assert trace.sohu_navigation.matrix_state == "confirmed"
        with pytest.raises(ValueError):
            bk.mark_sohu_matrix_state("private account text")
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.parametrize("stage", [
    "editor_navigation", "title_input", "body_editor", "body_media",
    "post_body_fields", "publish_control",
])
def test_editor_prepare_stage_survives_result_contract(stage: str) -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_pre_submit_stage(stage)
        assert _pre_submit_diagnostic(trace).stage == stage
        with pytest.raises(ValueError):
            bk.mark_pre_submit_stage("https://private.example/body")
        assert trace.stage == stage
    finally:
        bk.clear_pre_submit_trace()


def test_editor_navigation_result_uses_only_known_enum() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_editor_navigation_result("public_home")
        assert _pre_submit_diagnostic(trace).editor_navigation_result == "public_home"
        with pytest.raises(ValueError):
            bk.mark_editor_navigation_result("https://private.example/path")
        assert trace.editor_navigation_result == "public_home"
        trace.editor_navigation_result = "unexpected value"
        assert _pre_submit_diagnostic(trace).editor_navigation_result is None
    finally:
        bk.clear_pre_submit_trace()


def test_failure_substage_uses_only_fixed_enum() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_failure_substage("image_source_temporary")
        assert _pre_submit_diagnostic(trace).failure_substage == "image_source_temporary"
        with pytest.raises(ValueError):
            bk.mark_failure_substage("https://private.example/body")
        assert trace.failure_substage == "image_source_temporary"
        trace.failure_substage = "unexpected value"
        assert _pre_submit_diagnostic(trace).failure_substage is None
    finally:
        bk.clear_pre_submit_trace()



@pytest.mark.parametrize("category", [
    "intercepted", "detached", "disabled", "timeout", "other",
])
def test_toutiao_declaration_click_substage_survives_result_contract(
    category: str,
) -> None:
    trace = bk.PreSubmitTrace(
        failure_substage=f"toutiao_declaration_click_{category}"
    )
    diagnostic = _pre_submit_diagnostic(trace).model_dump()
    assert diagnostic["failure_substage"] == trace.failure_substage


def test_toutiao_declaration_probe_is_sanitized_before_serialization() -> None:
    trace = bk.PreSubmitTrace(stage="post_body_fields")
    valid = {
        "visible_matches": "1", "owners": "1", "attached": "yes",
        "visible": "yes", "enabled": "no", "occlusion": "blocked",
        "checked_before": "no", "checked_after": "unobserved",
    }
    trace.declaration_probe = {**valid, "private": "article body"}
    assert _pre_submit_diagnostic(trace).declaration_probe is None
    trace.declaration_probe = valid
    assert _pre_submit_diagnostic(trace).model_dump()["declaration_probe"] == valid
    trace.declaration_probe = {**valid, "owners": "article body"}
    assert _pre_submit_diagnostic(trace).declaration_probe is None
    with pytest.raises(ValueError):
        bk.mark_declaration_probe({**valid, "occlusion": "https://private.example"})


def test_word_sync_state_uses_only_fixed_enum() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_word_sync_state("low")
        assert _pre_submit_diagnostic(trace).word_sync_state == "low"
        with pytest.raises(ValueError):
            bk.mark_word_sync_state("private counter text")
        trace.word_sync_state = "unreviewed"
        assert _pre_submit_diagnostic(trace).word_sync_state is None
    finally:
        bk.clear_pre_submit_trace()


def test_frame_count_bucket_uses_only_fixed_enum() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_frame_count_bucket("2_plus")
        assert _pre_submit_diagnostic(trace).frame_count_bucket == "2_plus"
        with pytest.raises(ValueError):
            bk.mark_frame_count_bucket("https://private.example/frame")
        trace.frame_count_bucket = "many"
        assert _pre_submit_diagnostic(trace).frame_count_bucket is None
    finally:
        bk.clear_pre_submit_trace()


def test_final_request_and_receipt_status_use_only_fixed_enums() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_final_request_status("response_observed")
        bk.mark_final_receipt_status("business_accepted")
        diagnostic = _pre_submit_diagnostic(trace)
        assert diagnostic.final_request_status == "response_observed"
        assert diagnostic.final_receipt_status == "business_accepted"
        with pytest.raises(ValueError):
            bk.mark_final_request_status("https://private.example/path")
        with pytest.raises(ValueError):
            bk.mark_final_receipt_status("article body")
        trace.final_receipt_status = "unexpected"
        assert _pre_submit_diagnostic(trace).final_receipt_status is None
    finally:
        bk.clear_pre_submit_trace()


def test_stable_post_id_is_extracted_only_from_canonical_direct_urls() -> None:
    assert _stable_post_id_from_url("csdn", "https://blog.csdn.net/u/article/details/12345") == "12345"
    assert _stable_post_id_from_url("bilibili", "https://www.bilibili.com/opus/9988") == "9988"
    assert _stable_post_id_from_url("sohu", "https://www.sohu.com/a/123_456") == "123_456"
    assert _stable_post_id_from_url("baijiahao", "https://baijiahao.baidu.com/s?id=123456789") == "123456789"
    assert _stable_post_id_from_url("csdn", "https://evil.test/article/details/12345") == ""
    assert _stable_post_id_from_url("csdn", "https://blog.csdn.net/manage/article") == ""
    assert _stable_post_id_from_url("csdn", "https://blog.csdn.net/u/article/details/token") == ""


def test_zhihu_plain_verified_editor_evidence_is_strict() -> None:
    from app.api.publish import _zhihu_verified_plain_editor_evidence
    from app.schemas import FormatValidation

    valid = FormatValidation(
        strategy="insert_text",
        capability="plain",
        expected_structure={"text_length": 4730},
        actual_structure={"text_length": 4730},
        text_coverage=1.0,
        format_preserved=False,
        draft_reloaded=False,
        reason="editor_text_verified",
    )
    assert _zhihu_verified_plain_editor_evidence(valid) is True
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"format_preserved": True})) is False
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"draft_reloaded": True})) is False
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"text_coverage": 0.99})) is False
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"actual_structure": {"text_length": 4729}})) is False
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"actual_structure": {"text_length": 4730, "image": 1}})) is False
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"capability": "rich"})) is False
    assert _zhihu_verified_plain_editor_evidence(valid.model_copy(update={"strategy": "insert_html"})) is False


def test_toutiao_verified_editor_evidence_is_strict() -> None:
    from app.api.publish import _toutiao_verified_editor_evidence
    from app.schemas import FormatValidation

    valid = FormatValidation(
        strategy="html_only_paste",
        capability="rich",
        expected_structure={"text_length": 5223, "heading": 10, "bold": 27, "table": 1, "image": 0},
        actual_structure={"text_length": 5223, "heading": 10, "bold": 27, "table": 1, "image": 0},
        text_coverage=1.0,
        format_preserved=True,
        draft_reloaded=False,
        reason="write_dispatched",
    )
    assert _toutiao_verified_editor_evidence(valid) is True
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"strategy": "prosemirror_transaction"})) is True
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"strategy": "insert_html"})) is True
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"strategy": "insert_text"})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"format_preserved": False})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"draft_reloaded": True})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"text_coverage": 0.99})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"actual_structure": {"text_length": 5222, "image": 0}})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"actual_structure": {"text_length": 5223, "image": 1}})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"capability": "plain"})) is False
    assert _toutiao_verified_editor_evidence(valid.model_copy(update={"reason": "validated"})) is False
