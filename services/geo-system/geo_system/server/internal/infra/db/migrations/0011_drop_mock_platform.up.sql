-- 0011_drop_mock_platform.up.sql
--
-- 历史上为了开发测试,平台默认注册了一个 "mock" 平台适配器(永远健康、URL 是
-- https://mock.geo.local/p/...),并伴有数据库里残留的 platform_publish_rules /
-- platform_accounts / publish_records 行。
--
-- 上线后这套数据对超管和企业都没意义,反而占位、易误用、还无法在 UI 里"识别为系统内置"。
-- 这条 migration 把所有 platform_code='mock' 的关联记录一次性清干净。
--
-- 由于上层代码已经移除了 mock 适配器的 blank import,清理后即便有人在 DB 里手工
-- INSERT 一条 mock 规则,运行期 publisher.Lookup 也会找不到适配器,投递会显式报错而不是
-- "假成功",这是更安全的语义。

-- 发布记录:涉及 mock 平台的历史发送日志一并删掉
DELETE FROM publish_records WHERE platform_code = 'mock';

-- 平台账号:企业建过的 mock 账号
DELETE FROM platform_accounts WHERE platform_code = 'mock';

-- 发布规则:平台级 mock 规则
DELETE FROM platform_publish_rules WHERE platform_code = 'mock';
