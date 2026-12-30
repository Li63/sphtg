// Package captcha 打码平台(验证码识别)vendor 适配层。
//
// 设计(对齐 infra/pybrowser 的分层约定):
//   - 本包**只依赖标准库**,绝不 import 任何 domain/config 包 → 保持 infra 纯净、无循环依赖。
//   - Vendor 是 vendor-中立接口(首实现 geepass):上层按 Kind 传「一张验证码图 + 少量参数」,
//     拿回归一后的结构化结果(点选坐标 / 旋转角度 / 滑块距离)。留接口是为「字段可配、防锁定单家」。
//   - 只做**识别**,不做**执行**:返回坐标/角度后,点击/拖拽/过行为风控由调用方(Python 执行器)负责。
//     ——这与「打码解决识别层、解决不了行为风控层」的定论一致(见 docs 与项目记忆)。
//
// ⚠ Token 敏感:vendor API token 只经 Options 注入、只进请求体,绝不写日志/错误串/落库/回传。
package captcha

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Kind 验证码形态(vendor-中立)。vendor 内部据 Kind(+可选显式 TypeCode)映射到自家类型码。
const (
	KindClick  = "click"  // 点选:依次点文字/图标 → 按序坐标点
	KindRotate = "rotate" // 旋转:转正图 → 顺时针摆正角度
	KindSlider = "slider" // 滑块:缺口 → 横向缺口距离
	KindChar   = "char"   // 字符:扭曲字符 → 文本(通常本地 ddddocr 已够,此处仅兜底)
)

// Point 图内坐标(像素,相对验证码图左上角)。
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// SolveRequest vendor-中立识别请求。
type SolveRequest struct {
	Kind     string // 见 Kind*;必填
	TypeCode int    // 可选:显式 vendor 类型码,覆盖 Kind→code 默认映射;0 = 用 vendor 内置默认
	Image    []byte // 主图字节(旋转图 / 点选主图 / 滑块背景图);必填
	SubImage []byte // 副图字节(双图滑块的滑块小图);多数类型留空
	Ques     string // 点选:要按序点的文字(1~6 字);其余类型忽略
	Circular bool   // 旋转:图内容是否为圆形(百度旋转=true → 提精度);其余类型忽略
}

// SolveResult vendor-中立识别结果。按 Kind 取对应字段;Raw 恒带 vendor 原始内层结果,
// 供调用方处理 vendor 尚未归一的形态(如双图滑块的 tracks 轨迹)。
type SolveResult struct {
	Kind     string          `json:"kind"`
	Points   []Point         `json:"points,omitempty"`   // 点选:按序中心点(对角框会归一成中心点)
	Angle    float64         `json:"angle,omitempty"`    // 旋转:顺时针摆正角度(度)
	Distance int             `json:"distance,omitempty"` // 滑块:横向缺口距离(px)
	Text     string          `json:"text,omitempty"`     // 字符:识别文本
	Mark     string          `json:"mark,omitempty"`     // vendor 唯一标识(对账 / 识别错申诉退款)
	Vendor   string          `json:"vendor,omitempty"`   // 识别来源 vendor 名
	Raw      json.RawMessage `json:"raw,omitempty"`      // vendor 原始内层结果(data.data)
}

// Vendor 打码平台适配器。首实现 geepass;接口留作可插拔(防锁定单家、便于 mock)。
type Vendor interface {
	Name() string
	// Solve 识别一张验证码图。识别不出 / 余额不足 / 无权限等 vendor 业务失败 → *Error(带 vendor 状态码);
	// 网络 / 解析失败 → 普通 error。ctx 控制单次超时(vendor 内部再叠加自身 timeout 上界)。
	Solve(ctx context.Context, req SolveRequest) (*SolveResult, error)
}

// Error vendor 识别错误(带 vendor 原始状态码,便于上层区分「余额不足→告警运维」与「识别不出→回落人工」)。
type Error struct {
	Vendor string
	Code   int    // vendor 原始状态码(geepass:10002 余额不足 / 10014 识别不出 / 10011 token 失效 …)
	Msg    string // vendor 返回的说明(不含 token)
	Mark   string // 本次识别标识(若有)
}

func (e *Error) Error() string {
	return fmt.Sprintf("captcha(%s): code=%d %s", e.Vendor, e.Code, e.Msg)
}

// Options vendor 构造参数(app 层从 config 映射而来;infra 不 import config,只收原始值)。
type Options struct {
	Vendor     string       // "geepass"(默认);未知则 New 报错
	Endpoint   string       // 识别 API URL;空则用 vendor 默认
	Token      string       // ⚠敏感:vendor API token
	TimeoutMs  int          // 单次识别超时(ms);<=0 用 vendor 默认
	HTTPClient *http.Client // 可选:注入自定义 client(测试 / 代理);nil 用默认
}

// New 按 Options.Vendor 构造 vendor。token 空 / vendor 未知 → error
// (app 层据此保持 Captcha=nil,发文遇码回落人工兜底)。
func New(o Options) (Vendor, error) {
	switch strings.ToLower(strings.TrimSpace(o.Vendor)) {
	case "", "geepass":
		return newGeepass(o)
	default:
		return nil, fmt.Errorf("captcha: 未知 vendor %q", o.Vendor)
	}
}
