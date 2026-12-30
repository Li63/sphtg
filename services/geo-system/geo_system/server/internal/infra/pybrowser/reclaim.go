// reclaim.go 启动前的「孤儿端口回收」+ 子进程 env 收口。
//
// 背景(线上事故根因):geo-pybrowser 的 Bearer token 每次 geo-server 启动随机生成(randomToken),
// spawn 子进程时经 env 注入。geo-server 优雅退出会 Stop() 掉子进程;但被【硬杀】(SIGKILL/宝塔强制
// 重启/OOM/崩溃)时来不及 Stop,Python 子进程被 init 收养成【孤儿】继续占用 8230。下一代 geo-server:
//   - 生成新随机 token,新子进程 bind 8230 失败即退(端口被孤儿占),monitor 无限退避重启;
//   - 但 Healthy()=GET /healthz 无鉴权 → 孤儿恒 200 → resolver 误判「python 健康」不回落 go;
//   - 每次带鉴权的真实请求(登录/发文/池状态)都被孤儿按【旧 token】拒 → 401
//     "invalid or missing bearer token" → 用户侧「打开浏览器失败: pybrowser: login_required: ...」。
// 线上 /admin/sys/pybrowser/stats 的特征签名即此:healthy=true 而 pool_error/chromium_error 皆 401。
//
// 修复:每次 launch 前若端口已被占,先用 /healthz 指纹确认端口上确是 geo-pybrowser(绝不误杀恰好占端口
// 的其它进程),再回收孤儿(先 SIGTERM 让其收 chromium,宽限后仍在则 SIGKILL),等端口释放再拉起 ——
// 保证 Go 对话的是本次 spawn、token 一致、版本最新的子进程。回收失败不致命(bind 失败 → monitor 退避
// 重启 → 下次 launch 再回收),但打醒目日志给运维。killListenerOnPort 平台相关,见 signal_{unix,windows}.go。
package pybrowser

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"
)

// reclaimStaleListener 端口被占则回收孤儿 geo-pybrowser(见文件头)。仅在 spawn 模式的 launch 前调用
// (外部模式不 spawn、不 launch,天然不触发)。正常首启 / 崩溃后我方子进程已释放端口时,端口空闲直接返回。
func (s *Supervisor) reclaimStaleListener() {
	if !s.portInUse() {
		return
	}
	if !s.portLooksLikePyBrowser() {
		// 端口被非 geo-pybrowser 进程占用(端口冲突/配置错误):绝不误杀无辜进程,只报警。
		s.log.Warn("pybrowser 端口被非 geo-pybrowser 进程占用,拒绝自动回收(请排查端口冲突)",
			zap.String("host", s.opts.Host), zap.Int("port", s.opts.Port))
		return
	}
	s.log.Warn("检测到端口被遗留的 geo-pybrowser 孤儿进程占用(上一代 geo-server 未优雅退出),回收后以本次 token/版本重启",
		zap.String("host", s.opts.Host), zap.Int("port", s.opts.Port))
	if err := killListenerOnPort(s.opts.Port); err != nil {
		s.log.Warn("pybrowser 孤儿端口回收失败(新子进程将 bind 失败并退避重试;必要时请手动结束占用进程)",
			zap.Int("port", s.opts.Port), zap.Error(err))
		return
	}
	// 等端口释放(进程退出后内核回收 LISTEN 套接字;给个短上界兜底,超时也继续尝试启动)。
	for i := 0; i < 30; i++ {
		if !s.portInUse() {
			s.log.Info("pybrowser 孤儿进程已回收,端口已释放,继续启动", zap.Int("port", s.opts.Port))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.log.Warn("pybrowser 端口回收后仍未释放(仍尝试启动,失败则退避重启)", zap.Int("port", s.opts.Port))
}

// portInUse 端口是否已有监听者(TCP 拨号成功即在用)。
func (s *Supervisor) portInUse() bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", s.opts.Host, s.opts.Port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// portLooksLikePyBrowser 用无鉴权的 /healthz 指纹(返回 {"status":"ok","version":...})确认端口上是
// geo-pybrowser —— 回收前的安全闸:只回收我们自己的孤儿,绝不误杀恰好占该端口的其它服务。
func (s *Supervisor) portLooksLikePyBrowser() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return bytes.Contains(body, []byte(`"status"`)) && bytes.Contains(body, []byte(`"version"`))
}

// managedEnvKeys 是 supervisor 权威注入子进程的全部 GEO_PYBROWSER_* 键(见 launch)。
var managedEnvKeys = []string{
	"GEO_PYBROWSER_TOKEN",
	"GEO_PYBROWSER_HOST",
	"GEO_PYBROWSER_PORT",
	"GEO_PYBROWSER_DRIVER",
	"GEO_PYBROWSER_HEADLESS",
	"GEO_PYBROWSER_CHROMIUM_PATH",
	"GEO_PYBROWSER_STORAGE_DIR",
}

// childBaseEnv 继承 geo-server 环境,但剔除本 supervisor 会权威注入的 GEO_PYBROWSER_* 键 —— 防止
// geo-server 自身环境残留(如 docker 时代遗留的 GEO_PYBROWSER_TOKEN)与注入值形成【重复键】,子进程
// 依运行时 first/last-wins 读到旧值致 token 不一致 401。剔除后由 launch 追加权威值,消除任何歧义。
func childBaseEnv() []string {
	drop := make(map[string]struct{}, len(managedEnvKeys))
	for _, k := range managedEnvKeys {
		drop[k] = struct{}{}
	}
	src := os.Environ()
	out := make([]string, 0, len(src))
	for _, kv := range src {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			out = append(out, kv) // 无 '=' 的异常项原样保留
			continue
		}
		if _, skip := drop[kv[:eq]]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}
