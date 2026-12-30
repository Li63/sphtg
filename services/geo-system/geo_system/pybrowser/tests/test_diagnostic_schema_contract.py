from app.publishers import browserkit as bk
from app.schemas import PreSubmitDiagnostic


def test_every_recorded_failure_substage_crosses_python_result_schema() -> None:
    # An unaccepted value raises during failure handling and can hide the
    # original pre-submit stop. Exercise the complete recorder vocabulary.
    for substage in bk.FAILURE_SUBSTAGES:
        payload = PreSubmitDiagnostic(
            stage="editor_prepare", failure_substage=substage,
        ).model_dump()
        assert payload["failure_substage"] == substage
