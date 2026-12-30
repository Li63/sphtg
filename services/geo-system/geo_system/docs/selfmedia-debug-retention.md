# 自媒体调试包留存与清理

线上自媒体调试包只允许使用 `geo-pybrowser/selfmedia-debug-bundle@2`。
`@1` 可能包含页面 HTML、正文、控制台内容或带凭据的网络信息，禁止回放、下载或继续归档。

## 只读盘点

在 `geo_system/pybrowser` 下执行：

```bash
python -m app.debug_retention --root ../storage/selfmedia_debug
```

发布前还应执行统一的元数据盘点，覆盖旧测评压缩包、临时
`failure-debug` 目录以及没有有效 `manifest.json` 的孤儿目录：

```bash
python -m app.debug_retention --root ../storage --storage-inventory
```

如果调试包配置到了自定义目录或系统临时目录，必须把每个已确认的窄目录显式加入盘点，
不能直接扫描整个主目录或系统根目录：

```bash
python -m app.debug_retention --root ../storage --storage-inventory \
  --additional-root /absolute/narrow/custom-debug-root \
  --additional-root /absolute/narrow/temp-debug-root
```

统一盘点会把未知 schema、损坏清单和孤儿目录分别计数；单个坏清单不会中断其余盘点。
报告只返回数量和不可逆摘要，不读取压缩包、HTML、截图、Cookie 或
Storage 内容，也不提供批量删除开关。相关凭据轮换完成后，应由运维按摘要逐项确认并使用组织批准的安全删除流程处理。

输出只包含数量和不可逆的路径摘要，不输出目录名、正文或凭据。发现 `legacy > 0` 后：

1. 根据留存时间和涉及平台轮换 Cookie、Token及其它可复用凭据。
2. 让所有使用旧凭据的发布节点完成配置刷新。
3. 确认不再需要旧包进行取证；`@1` 不支持安全回放。
4. 再执行删除。

## 删除旧格式

只有完成凭据轮换后才可执行：

```bash
python -m app.debug_retention \
  --root ../storage/selfmedia_debug \
  --delete \
  --credentials-rotated \
  --confirm DELETE_LEGACY_SELF_MEDIA_DEBUG_BUNDLES
```

删除器只移除重新校验为 `@1` 的独立目录；拒绝宽泛根目录、符号链接、非法清单和未知格式。
不要把旧包复制到普通压缩包、对象存储或工单附件中。确需合规留存时，应先使用组织批准的加密归档流程和独立密钥，再从运行节点删除明文副本。

删除后重新运行只读盘点，验收条件是 `legacy == 0`，并检查所有新包均为 `@2`。
