package wechatmp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// 微信公众平台 API 基址(可被测试覆盖)。
var wxAPIBase = "https://api.weixin.qq.com"

// httpClient 给微信 API 调用统一超时(避免回调/客资热路径被外部慢调用拖垮)。
var httpClient = &http.Client{Timeout: 8 * time.Second}

// wxError 微信通用错误响应。errcode=0 为成功。
type wxError struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e wxError) err() error {
	if e.ErrCode == 0 {
		return nil
	}
	return fmt.Errorf("wechat api error %d: %s", e.ErrCode, e.ErrMsg)
}

// tokenResp /cgi-bin/token 响应。
type tokenResp struct {
	wxError
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// fetchAccessToken 用 appid+secret 换 access_token。
//
// 用 stable_token 接口(官方推荐):与普通 /cgi-bin/token 独立,force_refresh=false 时尽量返回【同一个】
// 仍有效的 token,不会像普通接口那样"取新 token 即作废旧 token"——多实例/节点并发时不再互踩使 token 失效
// (对应分析里"access_token 全局唯一、多实例刷新会互踩"的命门)。文档:Basic_Information/getStableAccessToken。
func fetchAccessToken(ctx context.Context, appID, secret string) (string, int, error) {
	if appID == "" || secret == "" {
		return "", 0, errors.New("appid/secret required")
	}
	body := map[string]any{
		"grant_type":    "client_credential",
		"appid":         appID,
		"secret":        secret,
		"force_refresh": false,
	}
	var r tokenResp
	u := fmt.Sprintf("%s/cgi-bin/stable_token", wxAPIBase)
	if err := postJSON(ctx, u, body, &r); err != nil {
		return "", 0, err
	}
	if err := r.err(); err != nil {
		return "", 0, err
	}
	if r.AccessToken == "" {
		return "", 0, errors.New("empty access_token")
	}
	exp := r.ExpiresIn
	if exp <= 0 {
		exp = 7200
	}
	return r.AccessToken, exp, nil
}

// qrCreateResp 带参二维码创建响应。
type qrCreateResp struct {
	wxError
	Ticket        string `json:"ticket"`
	URL           string `json:"url"`
	ExpireSeconds int    `json:"expire_seconds"`
}

// createSceneQRCode 创建临时带参二维码(scene_str 承载来源企业 id 等)。返回展示用图片 URL。
// expireSeconds<=0 时默认 30 天(微信临时码上限 30 天)。
func createSceneQRCode(ctx context.Context, accessToken, sceneStr string, expireSeconds int) (imageURL, ticket string, err error) {
	// 微信 QR_STR_SCENE 的 scene_str 限 1-64 字节,超长微信直接报错(纯防御,当前承载企业 id 远小于 64)。
	if l := len(sceneStr); l == 0 || l > 64 {
		return "", "", errors.New("scene_str 长度需为 1-64 字节")
	}
	if expireSeconds <= 0 || expireSeconds > 2592000 {
		expireSeconds = 2592000
	}
	body := map[string]any{
		"expire_seconds": expireSeconds,
		"action_name":    "QR_STR_SCENE",
		"action_info":    map[string]any{"scene": map[string]any{"scene_str": sceneStr}},
	}
	var r qrCreateResp
	u := fmt.Sprintf("%s/cgi-bin/qrcode/create?access_token=%s", wxAPIBase, url.QueryEscape(accessToken))
	if err := postJSON(ctx, u, body, &r); err != nil {
		return "", "", err
	}
	if err := r.err(); err != nil {
		return "", "", err
	}
	// 拿 ticket 换展示图(微信固定二维码图地址)。
	img := "https://mp.weixin.qq.com/cgi-bin/showqrcode?ticket=" + url.QueryEscape(r.Ticket)
	return img, r.Ticket, nil
}

// templateData 模板消息一个字段(微信要求 {value, color})。
type templateData struct {
	Value string `json:"value"`
	Color string `json:"color,omitempty"`
}

// sendTemplateMessage 给某 openid 发模板消息(需公众号后台已审核该 template_id)。
func sendTemplateMessage(ctx context.Context, accessToken, openID, templateID, jumpURL string, data map[string]templateData) error {
	body := map[string]any{
		"touser":      openID,
		"template_id": templateID,
		"url":         jumpURL,
		"data":        data,
	}
	var r wxError
	u := fmt.Sprintf("%s/cgi-bin/message/template/send?access_token=%s", wxAPIBase, url.QueryEscape(accessToken))
	if err := postJSON(ctx, u, body, &r); err != nil {
		return err
	}
	return r.err()
}

// ── 已申请模板列表(供配置方下拉选择,免手填 template_id) ──────────────────────

// PrivateTemplate get_all_private_template 返回的一个模板(对外暴露:前端下拉用)。
//   Content 形如 "{{first.DATA}}\n类型:{{keyword1.DATA}}\n...\n{{remark.DATA}}",
//   前端据此解析出该模板的真实字段名(first/keyword1/.../remark 或 thing1/time2/...)。
type PrivateTemplate struct {
	TemplateID      string `json:"template_id"`
	Title           string `json:"title"`
	PrimaryIndustry string `json:"primary_industry"`
	DeputyIndustry  string `json:"deputy_industry"`
	Content         string `json:"content"`
	Example         string `json:"example"`
}

// allTemplateResp /cgi-bin/template/get_all_private_template 响应。
type allTemplateResp struct {
	wxError
	TemplateList []PrivateTemplate `json:"template_list"`
}

// getAllPrivateTemplates 拉取该认证服务号在微信后台【已添加/已审核】的全部模板。
func getAllPrivateTemplates(ctx context.Context, accessToken string) ([]PrivateTemplate, error) {
	var r allTemplateResp
	u := fmt.Sprintf("%s/cgi-bin/template/get_all_private_template?access_token=%s", wxAPIBase, url.QueryEscape(accessToken))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if err := doJSON(req, &r); err != nil {
		return nil, err
	}
	if err := r.err(); err != nil {
		return nil, err
	}
	return r.TemplateList, nil
}

// ── 自定义菜单(需求4) ───────────────────────────────────────────────────────

// createMenu 下发自定义菜单。menuJSON 是 {"button":[...]} 结构(由 service 拼好)。
func createMenu(ctx context.Context, accessToken string, menuJSON json.RawMessage) error {
	var r wxError
	u := fmt.Sprintf("%s/cgi-bin/menu/create?access_token=%s", wxAPIBase, url.QueryEscape(accessToken))
	// menuJSON 已是合法 JSON,直接作为 body 透传(postJSON 会 re-marshal map,这里走原始字节)。
	if err := postRawJSON(ctx, u, menuJSON, &r); err != nil {
		return err
	}
	return r.err()
}

// deleteMenu 删除自定义菜单(清空)。
func deleteMenu(ctx context.Context, accessToken string) error {
	var r wxError
	u := fmt.Sprintf("%s/cgi-bin/menu/delete?access_token=%s", wxAPIBase, url.QueryEscape(accessToken))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if err := doJSON(req, &r); err != nil {
		return err
	}
	return r.err()
}

// selfMenuButton get_current_selfmenu_info 的按钮节点。
//
// 注意:该接口里二级菜单是 {"sub_button":{"list":[...]}}(比 menu/create 多包一层 list);
// 而通过 API(menu/create)下发的菜单经此接口查回时,sub_button 可能直接是数组 —— 两种形态都要兼容,
// 故 SubButton 用 RawMessage 延迟解析(见 parseSubButtons)。
type selfMenuButton struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Key       string          `json:"key"`
	URL       string          `json:"url"`
	SubButton json.RawMessage `json:"sub_button"`
}

// parseSubButtons 兼容两种二级菜单形态:{"list":[...]}(后台手动配置)与 [...](API 下发回查)。
func parseSubButtons(raw json.RawMessage) []selfMenuButton {
	if len(raw) == 0 {
		return nil
	}
	var wrapped struct {
		List []selfMenuButton `json:"list"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.List != nil {
		return wrapped.List
	}
	var arr []selfMenuButton
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr
	}
	return nil
}

// selfMenuResp /cgi-bin/get_current_selfmenu_info 响应:公众号【当前生效】的自定义菜单
// (含在微信公众平台后台手动配置、而非本系统下发的菜单)。
type selfMenuResp struct {
	wxError
	IsMenuOpen   int `json:"is_menu_open"`
	SelfMenuInfo struct {
		Button []selfMenuButton `json:"button"`
	} `json:"selfmenu_info"`
}

// getCurrentSelfMenuInfo 拉取公众号当前生效的自定义菜单配置(用于「从微信反向导入」)。
// 相比 menu/get(仅能查 API 下发的菜单),本接口连后台手动配置的菜单也能查回。
func getCurrentSelfMenuInfo(ctx context.Context, accessToken string) (*selfMenuResp, error) {
	var r selfMenuResp
	u := fmt.Sprintf("%s/cgi-bin/get_current_selfmenu_info?access_token=%s", wxAPIBase, url.QueryEscape(accessToken))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if err := doJSON(req, &r); err != nil {
		return nil, err
	}
	if err := r.err(); err != nil {
		return nil, err
	}
	return &r, nil
}

// ── HTTP 小工具 ─────────────────────────────────────────────────────────────

// postRawJSON 用已序列化好的 JSON 字节作 body POST(menu/create 的 button 树已是合法 JSON,
// 不能再过 map 序列化丢字段顺序/类型)。
func postRawJSON(ctx context.Context, u string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return doJSON(req, out)
}

func postJSON(ctx context.Context, u string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return doJSON(req, out)
}

func doJSON(req *http.Request, out any) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("wechat http %d: %s", resp.StatusCode, truncate(string(data), 200))
	}
	return json.Unmarshal(data, out)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
