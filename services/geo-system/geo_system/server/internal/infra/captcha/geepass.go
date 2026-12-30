// geepass.go 极通识别(geepass.cn)vendor 实现。
//
// 识别端点 = POST https://api.geepass.cn/api/recognize/captcha(JSON,非 multipart)。
// 请求三固定参:token(string)、type(int = 验证码的 code,**非** doc 页 id)、image(base64,无 data: 前缀);
// 各类型再叠加自身入参(点选 ques/center、旋转 is_circular、双图滑块 slide_image/bg_image)。
// 响应统一封装:{code, msg, data:{time, mark, data:<按类型的结果>}};**code=10000 才是成功**
// (10000 系列是识别 API 的业务码,与 portal 站点自身接口的 200 不是一回事)。
//
// 契约来源:geepass 后台 /portal/captcha/detail 与官方文档示例(2026-07 实扒 + 真图实测)。
package captcha

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	geepassDefaultEndpoint = "https://api.geepass.cn/api/recognize/captcha"
	geepassCodeOK          = 10000 // 识别成功;其余为失败(10002 余额不足 / 10011 token 失效 / 10014 识别不出 …)
	geepassDefaultTimeout  = 20 * time.Second
)

// geepassCodeBalance geepass「余额不足」状态码——上层据此告警运维充值,区别于「识别不出」的回落人工。
const geepassCodeBalance = 10002

// geepassDefaultCode 内置 Kind→通用类型码 默认映射(可被 SolveRequest.TypeCode 覆盖)。
//   通用字符顺序点选 30111 / 单图旋转 40300 / 滑块缺口检测 20110。
var geepassDefaultCode = map[string]int{
	KindClick:  30111,
	KindRotate: 40300,
	KindSlider: 20110,
}

type geepass struct {
	endpoint string
	token    string
	timeout  time.Duration
	http     *http.Client
}

func newGeepass(o Options) (*geepass, error) {
	token := strings.TrimSpace(o.Token)
	if token == "" {
		return nil, errors.New("captcha(geepass): token 为空,未启用")
	}
	endpoint := strings.TrimSpace(o.Endpoint)
	if endpoint == "" {
		endpoint = geepassDefaultEndpoint
	}
	timeout := geepassDefaultTimeout
	if o.TimeoutMs > 0 {
		timeout = time.Duration(o.TimeoutMs) * time.Millisecond
	}
	hc := o.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	return &geepass{endpoint: endpoint, token: token, timeout: timeout, http: hc}, nil
}

func (g *geepass) Name() string { return "geepass" }

// gpEnvelope geepass 统一响应封装。
type gpEnvelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		Time float64         `json:"time"`
		Mark string          `json:"mark"`
		Data json.RawMessage `json:"data"` // 按类型的识别结果(点选 targets / 旋转 angle / 滑块 target …)
	} `json:"data"`
}

func (g *geepass) Solve(ctx context.Context, req SolveRequest) (*SolveResult, error) {
	if len(req.Image) == 0 {
		return nil, errors.New("captcha(geepass): image 为空")
	}
	code := req.TypeCode
	if code == 0 {
		code = geepassDefaultCode[req.Kind]
	}
	if code == 0 {
		return nil, fmt.Errorf("captcha(geepass): 无法解析类型码(kind=%q,且未指定 type_code)", req.Kind)
	}

	// 组请求体。token 只进 body,绝不入日志/错误串。
	body := map[string]any{
		"token": g.token,
		"type":  code,
		"image": base64.StdEncoding.EncodeToString(req.Image),
	}
	switch req.Kind {
	case KindClick:
		if req.Ques != "" {
			body["ques"] = req.Ques
		}
		body["center"] = true // 返回目标中心点,直接点击(否则返对角框,还要自己算中心)
	case KindRotate:
		if req.Circular {
			body["is_circular"] = true // 圆形内容(百度旋转)→ 提精度
		}
	case KindSlider:
		body["center"] = true
		if len(req.SubImage) > 0 { // 双图滑块:滑块小图 + 背景图分开传
			body["slide_image"] = base64.StdEncoding.EncodeToString(req.SubImage)
			body["bg_image"] = base64.StdEncoding.EncodeToString(req.Image)
		}
	}

	cctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("captcha(geepass): marshal: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(cctx, http.MethodPost, g.endpoint, bytes.NewReader(buf))
	if err != nil {
		return nil, fmt.Errorf("captcha(geepass): build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := g.http.Do(httpReq)
	if err != nil {
		// 网络失败(err 由 http 生成,不含请求体/token)。
		return nil, fmt.Errorf("captcha(geepass): request: %w", err)
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // 含 draw 示意图时体积略大,留足头寸
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("captcha(geepass): http %d", resp.StatusCode)
	}

	var env gpEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("captcha(geepass): decode: %w", err)
	}
	if env.Code != geepassCodeOK {
		return nil, &Error{Vendor: "geepass", Code: env.Code, Msg: env.Msg, Mark: env.Data.Mark}
	}

	out := &SolveResult{Kind: req.Kind, Mark: env.Data.Mark, Vendor: "geepass", Raw: env.Data.Data}
	if err := parseGeepassResult(req.Kind, env.Data.Data, out); err != nil {
		return nil, err
	}
	return out, nil
}

// parseGeepassResult 按 Kind 从内层 data 解出归一字段。解不出结构性字段即报错(除滑块外);
// 无论如何 out.Raw 已带原始体,调用方可兜底自行处理未归一形态。
func parseGeepassResult(kind string, raw json.RawMessage, out *SolveResult) error {
	switch kind {
	case KindRotate:
		var r struct {
			Angle float64 `json:"angle"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("captcha(geepass): parse rotate angle: %w", err)
		}
		out.Angle = r.Angle
	case KindClick:
		var r struct {
			Targets [][]int `json:"targets"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("captcha(geepass): parse click targets: %w", err)
		}
		out.Points = targetsToPoints(r.Targets)
	case KindSlider:
		// 缺口检测 target 可能是 [x,y](center) 或 [x1,y1,x2,y2](对角);取横向 x 作缺口距离。
		// 双图滑块的 tracks/其它形态不在此归一——调用方从 Raw 取。解不出不算致命。
		var r struct {
			Target []int `json:"target"`
		}
		if err := json.Unmarshal(raw, &r); err == nil && len(r.Target) > 0 {
			out.Distance = r.Target[0]
		}
	}
	return nil
}

// targetsToPoints 把 geepass targets 归一成中心点:
//   - [x, y]             → 直接中心点(center=true 请求返回)
//   - [x1, y1, x2, y2]   → 取对角框中心
//
// 其它长度(异常)跳过。
func targetsToPoints(targets [][]int) []Point {
	pts := make([]Point, 0, len(targets))
	for _, t := range targets {
		switch len(t) {
		case 2:
			pts = append(pts, Point{X: t[0], Y: t[1]})
		case 4:
			pts = append(pts, Point{X: (t[0] + t[2]) / 2, Y: (t[1] + t[3]) / 2})
		}
	}
	return pts
}
