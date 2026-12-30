"""The frozen online executor must carry the rule files it loads."""

from pathlib import Path


def test_online_spec_bundles_toutiao_page_rules() -> None:
    root = Path(__file__).resolve().parents[1]
    spec = (root / "geo_pybrowser.spec").read_text(encoding="utf-8")
    assert (root / "app/publishers/platform_rules/toutiao.json").is_file()
    assert (root / "app/publishers/platform_rules/toutiao-2026-12-06.2.json").is_file()
    assert "_toutiao_stable_cover_rules" in spec
    assert (root / "app/publishers/platform_rules/toutiao-list.json").is_file()
    assert "_toutiao_list_rules" in spec
    assert '"platform_rules", "toutiao.json"' in spec
    assert 'datas.append((_toutiao_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/toutiao-2026-12-05.3.json").is_file()
    assert 'datas.append((_toutiao_last_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/toutiao-2026-12-05.2.json").is_file()
    assert 'datas.append((_toutiao_prior_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/toutiao-2026-11-27.2.json").is_file()
    assert 'datas.append((_toutiao_previous_rules, "app/publishers/platform_rules"))' in spec


def test_online_spec_bundles_zhihu_page_rules() -> None:
    root = Path(__file__).resolve().parents[1]
    spec = (root / "geo_pybrowser.spec").read_text(encoding="utf-8")
    assert (root / "app/publishers/platform_rules/zhihu.json").is_file()
    assert '"platform_rules", "zhihu.json"' in spec
    assert 'datas.append((_zhihu_rules, "app/publishers/platform_rules"))' in spec


def test_online_spec_bundles_sohu_page_rules() -> None:
    root = Path(__file__).resolve().parents[1]
    spec = (root / "geo_pybrowser.spec").read_text(encoding="utf-8")
    assert (root / "app/publishers/platform_rules/sohu.json").is_file()
    assert '"platform_rules", "sohu.json"' in spec
    assert 'datas.append((_sohu_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/sohu-2026-12-06.1.json").is_file()
    assert 'datas.append((_sohu_previous_current_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/sohu-2026-12-05.3.json").is_file()
    assert 'datas.append((_sohu_last_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/sohu-2026-12-05.2.json").is_file()
    assert 'datas.append((_sohu_intermediate_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/sohu-2026-12-05.1.json").is_file()
    assert 'datas.append((_sohu_prior_rules, "app/publishers/platform_rules"))' in spec
    assert (root / "app/publishers/platform_rules/sohu-2026-12-02.2.json").is_file()
    assert 'datas.append((_sohu_previous_rules, "app/publishers/platform_rules"))' in spec


def test_online_spec_bundles_baijiahao_page_rules() -> None:
    root = Path(__file__).resolve().parents[1]
    spec = (root / "geo_pybrowser.spec").read_text(encoding="utf-8")
    assert (root / "app/publishers/platform_rules/baijiahao.json").is_file()
    assert '"platform_rules", "baijiahao.json"' in spec
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.1.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.2.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.3.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.4.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.5.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.6.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.7.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.8.json").is_file()
    assert (root / "app/publishers/platform_rules/baijiahao-2026-12-06.9.json").is_file()
    assert "_baijiahao_native_paste_rules" in spec
    assert "_baijiahao_editor_shape_rules" in spec
    assert "_baijiahao_lifecycle_rules" in spec
    assert "_baijiahao_long_wait_rules" in spec
    assert "_baijiahao_all_unready_rules" in spec
    assert "_baijiahao_focus_reprobe_rules" in spec
    assert 'datas.append((_baijiahao_stable_rules, "app/publishers/platform_rules"))' in spec
    assert 'datas.append((_baijiahao_rules, "app/publishers/platform_rules"))' in spec
