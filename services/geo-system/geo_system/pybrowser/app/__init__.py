"""geo-pybrowser:geo_system 浏览器执行层(Python / Playwright / asyncio)。

定位:**纯浏览器执行器**。队列、per-tenant 串行、去重、僵尸回收、共享表隔离、
退费幂等、代理分配、cookie 解密全部留在 Go;本服务只暴露幂等、可取消、无业务
状态的执行 API(登录会话的 page 句柄除外,其本质有状态)。

设计总纲见 ../docs/pybrowser-migration-design.md。
"""

__version__ = "0.8.1"
