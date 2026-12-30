-- ============================================================================
-- 0093 · prompt_templates 新增「正文加密」标记(防复刻升级:节点正文密文落库)。
--
-- 背景:0070 的 content_locked 只在【接口层】对代理屏蔽正文,但正文仍以【明文】物理落在
-- 节点本地库——掌控节点服务器的代理可 SELECT content 或用 license 直接 curl 中心拿明文。
--
-- 本列把防护从「接口屏蔽」升级到「静态加密」:
--   content_encrypted=1 表示 content 列存的是【中心 master_key 加密的密文】(AES-256-GCM,base64)。
--   节点的 master_key 与中心不同(节点自填、中心从不下发),故节点无法解密,只能在生成时把密文
--   随 LLM 调用回传中心,由中心解密 + 插值 + 拼 prompt + 跑 LLM,只回文章——节点全程不接触明文。
--
-- 与 content_locked 的区别(刻意分离两个信号):
--   content_locked   = 视图信号(接口是否对调用者屏蔽正文)
--   content_encrypted= 路由信号(生成时本地插值 还是 回中心解密插值)
--
-- 默认 0:中心系统模板、节点自建模板、存量数据都是明文,走原本地插值路径,不受影响。
-- 仅节点从中心「拉取」的上游副本(及其被客户 CopyToTenant 拷贝出的副本)为 1。
-- ============================================================================
ALTER TABLE `prompt_templates`
  ADD COLUMN `content_encrypted` TINYINT NOT NULL DEFAULT 0
    COMMENT '1=content列是中心master_key加密密文(节点防复刻,生成时回中心解密);0=明文';
