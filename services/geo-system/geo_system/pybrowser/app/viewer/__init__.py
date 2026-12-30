"""可视化登录/操作 viewer 包(CDP screencast 双向桥)。

逐字节移植自 Go server/internal/domain/metric/prober/viewer.go:
  - screencast.py  Playwright 裸 CDP 实现 startScreencast/screencastFrame → frameMsg、
                   收 inputMsg → Input.dispatch*(+剪贴板),命门照搬(见该文件头注释)。
  - sessions.py    viewer 会话注册表:session_id → page 句柄(login.py 注册,api/viewer.py 取用)。

前端协议冻结(MetricInteractiveBrowser.vue / SelfMediaBrowserViewer.vue):
  frameMsg{type,data,device_width,device_height,scale,offset_top}
  inputMsg{type,action,x,y,button,click_count,delta_x,delta_y,key,code,key_code,text,modifiers}
  statusMsg{type,status,message}
  clipboardMsg{type,text}
Python 产出/消费同字段,前端零改。
"""

from .screencast import ScreencastBridge, ViewerOpts
from .sessions import ViewerSession, registry

__all__ = [
    "ScreencastBridge",
    "ViewerOpts",
    "ViewerSession",
    "registry",
]
