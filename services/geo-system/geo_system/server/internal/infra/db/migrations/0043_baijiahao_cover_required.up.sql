-- 0043_baijiahao_cover_required.up.sql
--
-- 百家号没封面 publish-btn 会被静默拒,运营在 portal 只看到「未抓到发布链接」
-- 这种含糊错误。0038 的 DSL 把 upload_image 整段标 best_effort:true,确实让流水线
-- 跑得完,但最终留下一个无法定位的 ErrUnknown,用户体验非常差(参考本轮排查:
-- 用户感知"卡在图片上传",其实是无封面文章被无意中发到了百家号)。
--
-- 修复策略:在 baijiahao browser_steps 的**第一步**插入一段 eval,校验
-- {{image.cover.path}} 非空。空时 throw Error,publisher 直接报 ErrUnknown,
-- error_message 含 "baijiahao_cover_required" 让运营一眼定位。这一步在 goto
-- 之前,连 chromium 都不会启动 → 节省资源、错误反馈即时。
--
-- 这种做法跟 0038 / 后续 0045 解耦:DSL 形状变化不影响本步语义。回滚用 JSON_REMOVE
-- 反向定位第 0 步,且校验 script 包含 'baijiahao_cover_required' 关键字,避免误删
-- 别人后续插的步骤。

UPDATE `platform_publish_rules`
SET `browser_steps` = JSON_ARRAY_INSERT(
  `browser_steps`,
  '$[0]',
  JSON_OBJECT(
    'action', 'eval',
    'script', 'function(){if(!("{{image.cover.path}}").length){throw new Error("baijiahao_cover_required: 文章无封面,不能发到百家号");}return true;}'
  )
)
WHERE `platform_code` = 'baijiahao'
  AND JSON_LENGTH(`browser_steps`) > 0;
