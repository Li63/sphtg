package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// FedClient 节点侧联邦客户端:封装节点 → 中心的 /api/v1/node/* 调用(带 X-Node-License)。
//
// 用途(node 模式):
//   - 启动连通性自检(Account)
//   - 生成/发文回中心计量扣费(ConsumeCredit / PublishMedia)
//   - 充值跳转中心收款(Recharge)、失败冲销(Refund)
//   - 检查发布包更新(ReleaseLatest)
type FedClient struct {
	base    string
	license string
	http    *http.Client
	aiHTTP  *http.Client // AI 代理(LLM/图片):无固定超时,靠 ctx/上层控制(生成可能数十秒~分钟)
}

// compiledCentralAPI 中心对接基础 URL,编译期写入二进制(由超管打包时通过 -ldflags -X 设置)。
// 默认 https://www.yxjai.cn。代理不能在 config 配置中心地址 —— 一律由超管管控。
var compiledCentralAPI = "https://www.yxjai.cn"

// compiledMode 运行形态,编译期写入二进制:中心打包节点发布包时设为 "node"。
// 据此让安装向导知道"这是节点构建"(要求填 license),且 node 行为不可被 config 翻转。
var compiledMode = "central"

// IsNode 当前二进制是否为独立节点构建(编译期固化)。
func IsNode() bool { return compiledMode == "node" }

// ModeLdflag 返回 go build -ldflags 用的 -X 片段,把 compiledMode 设为 node。
func ModeLdflag() string {
	return "-X github.com/yuanxujie/geo-system/internal/domain/node.compiledMode=node"
}

// CentralAPI 返回编译期写入的中心地址(去尾斜杠)。
func CentralAPI() string { return strings.TrimRight(strings.TrimSpace(compiledCentralAPI), "/") }

// CentralAPILdflag 返回给 go build -ldflags 用的 -X 片段,把 url 写进 compiledCentralAPI。
func CentralAPILdflag(url string) string {
	return "-X github.com/yuanxujie/geo-system/internal/domain/node.compiledCentralAPI=" + url
}

// NewFedClient 仅由 LicenseKey 构造;中心地址恒取编译期写入值,不读 config。
func NewFedClient(licenseKey string) *FedClient {
	return &FedClient{
		base:    CentralAPI(),
		license: strings.TrimSpace(licenseKey),
		http:    &http.Client{Timeout: 20 * time.Second},
		aiHTTP:  &http.Client{Timeout: 0}, // 靠 ctx 控制超时
	}
}

// ── AI 代理(节点模式:LLM/图片调用代理到中心,中心用中心 key 执行)──────────────

// PostAI 通用 AI POST(用 aiHTTP 宽松超时);body→JSON,响应解码进 out。
func (c *FedClient) PostAI(ctx context.Context, path string, body, out any) error {
	// aiHTTP Timeout=0:上层没设 deadline 时兜底 60s,避免中心挂起致 node 无限 hang。
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerNodeLicense, c.license)
	resp, err := c.aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		ce := &CentralError{Status: resp.StatusCode, Message: fmt.Sprintf("central %s: %d %s", path, resp.StatusCode, truncate(string(data), 200))}
		// 中心对「确定性业务拒单」会回结构化 {error_code, business_rejected:true};解析出 Code 供上层(如媒体投放)
		// 区分「确定未受理→立即退款」与传输级/5xx「不确定→保扣待核对」。其它端点不带这些字段,Code 留空、行为不变。
		var br struct {
			ErrorCode        string `json:"error_code"`
			BusinessRejected bool   `json:"business_rejected"`
		}
		if json.Unmarshal(data, &br) == nil && br.BusinessRejected && br.ErrorCode != "" {
			ce.Code = br.ErrorCode
		}
		return ce
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// CentralError 中心联邦端点返回 >=400 时的结构化错误,携带 HTTP 状态 + 业务错误码(中心回了 error_code+business_rejected 时)。
// 实现 error;上层可用 errors.As 取出区分「确定性业务拒单」(Code 非空)与传输级/5xx 不确定错误(Code 空)。
type CentralError struct {
	Status  int
	Code    string
	Message string
}

func (e *CentralError) Error() string { return e.Message }

// LLMStream 向中心 /node/llm/stream 发起 SSE,逐 data 行回调 onPayload(payload 为原始 chunk 字符串)。
// 中心心跳的 ": ping" 等非 data 行忽略(节点侧 llm.Service 自带心跳维持 node→用户 连接)。
func (c *FedClient) LLMStream(ctx context.Context, body any, onPayload func(payload string)) error {
	// 通常上层 llm.Service 已包 StreamMaxDuration;直接调用时兜底 300s,防无限 hang。
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 300*time.Second)
		defer cancel()
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/node/llm/stream", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerNodeLicense, c.license)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("central llm stream: %d %s", resp.StatusCode, truncate(string(data), 200))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	sawTerminal := false
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		if payload := strings.TrimSpace(line[len("data:"):]); payload != "" {
			if payload == "[DONE]" {
				sawTerminal = true
			} else if !sawTerminal {
				var sig struct {
					Finish string `json:"finish"`
					Error  string `json:"error"`
				}
				if json.Unmarshal([]byte(payload), &sig) == nil && (sig.Finish != "" || sig.Error != "") {
					sawTerminal = true
				}
			}
			onPayload(payload)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !sawTerminal {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// Enabled 是否可用:中心地址编译期恒有,只需授权密钥就绪。
func (c *FedClient) Enabled() bool { return c.base != "" && c.license != "" }

func (c *FedClient) do(method, path string, body, out any) error {
	_, err := c.doOnce(method, path, body, out)
	return err
}

// doOnce 执行一次请求,返回 (HTTP 状态码, error)。
// statusCode==0 表示传输层失败(请求未拿到响应:连接被拒 / 超时 / 重置等);
// statusCode>=400 表示拿到了响应但服务端报错。供 doIdempotent 区分"可否重试"。
func (c *FedClient) doOnce(method, path string, body, out any) (int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerNodeLicense, c.license)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err // 传输层失败:未拿到响应
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("central %s %s: %d %s", method, path, resp.StatusCode, truncate(string(data), 200))
	}
	if out != nil {
		return resp.StatusCode, json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

// doIdempotent 仅用于「中心按 refType+refID 幂等」的计量接口(consume / media publish / refund):
// 对传输层失败(status==0)与服务端 5xx 做有限重试 + 退避,跨越中心短暂抖动 / 重启窗口;
// 4xx(如 402 余额/算力不足)是确定性结果,不重试。
//
// 安全性依赖中心幂等:即便首个请求其实已在中心扣费成功、只是响应丢了,重试再次送达也不会
// 双扣(中心 ChargeNode*/RefundByRef 按 ref 去重)。总重试预算设上限,避免连续 timeout 叠加把
// 调用方(如 StartTask)拖太久。
func (c *FedClient) doIdempotent(method, path string, body, out any) error {
	const maxAttempts = 3
	deadline := time.Now().Add(25 * time.Second)
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		status, err := c.doOnce(method, path, body, out)
		if err == nil {
			return nil
		}
		lastErr = err
		// 4xx:确定性失败(重试也一样),直接返回。
		if status != 0 && status < 500 {
			return err
		}
		if attempt == maxAttempts || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Duration(attempt) * 300 * time.Millisecond) // 300ms, 600ms
	}
	return lastErr
}

// headerNodeLicense 与 middleware.HeaderNodeLicense 保持一致(此处常量化避免反向依赖 app 层)。
const headerNodeLicense = "X-Node-License"

// AccountInfo 节点在中心的额度。
type AccountInfo struct {
	AgentTenantID  int64 `json:"agent_tenant_id"`
	Credits        int64 `json:"credits"`
	BalanceCents   int64 `json:"balance_cents"`
	CreditsPerYuan int64 `json:"credits_per_yuan"`
	// 已分配给客户、待消费核销的预扣池余量(充值即从 Credits/BalanceCents 转入,消费时核销)。
	PoolCredits int64 `json:"pool_credits"`
	PoolCents   int64 `json:"pool_cents"`
	// DashboardFabricationAllowed 本节点所属代理是否被中心授权「看板真假参半」(由中心超管控制)。
	// node 据此决定客户看板能否 ratio>0;拉取失败时节点侧 fail-closed 当未授权(纯真)。
	DashboardFabricationAllowed bool `json:"dashboard_fabrication_allowed"`
	// SelfmediaAgentEnabled 本节点所属代理是否被中心授权「自媒体发文」能力(由中心超管控制)。
	// node 据此决定能否为本地客户开启 selfmedia_enabled;拉取失败时节点侧 fail-closed 当未授权。
	SelfmediaAgentEnabled bool `json:"selfmedia_agent_enabled"`
	// CustomSiteAgentEnabled 本节点所属代理是否被中心授权「自定义站点」能力(迁移 0169,同上口径)。
	// 老中心不下发该字段时 JSON 缺省 false = fail-closed。
	CustomSiteAgentEnabled bool `json:"custom_site_agent_enabled"`
}

func (c *FedClient) Account() (*AccountInfo, error) {
	var a AccountInfo
	if err := c.do(http.MethodGet, "/api/v1/node/account", nil, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// WalletTransactions 查本节点代理在中心账户的资金流水(kind=balance 余额 / credit 算力)。
// 返回中心原样 JSON({items,total},与中心 WalletHandler.Transactions 同形),节点 admin 端点直接透传给前端,
// 避免在 node 包复刻 wallet/credit 的流水结构、中心加字段节点无感知。
func (c *FedClient) WalletTransactions(kind string, page, pageSize int) (json.RawMessage, error) {
	if kind != "credit" {
		kind = "balance"
	}
	var raw json.RawMessage
	path := fmt.Sprintf("/api/v1/node/wallet-transactions?kind=%s&page=%d&page_size=%d", kind, page, pageSize)
	if err := c.do(http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ConsumeCredit 回中心扣算力值(action: article|image|metric|image_annotate;refID 为节点本地记录 id)。
// image_annotate 按 image 计价但占独立命名空间桶(避开生图 image_gen_jobs.id 与标注 media_items.id 重号)。
// 中心按 refType+refID 幂等,故用 doIdempotent 对抖动/重启做安全重试(不会双扣)。
func (c *FedClient) ConsumeCredit(action string, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/credit/consume",
		map[string]any{"action": action, "ref_id": refID}, nil)
}

// PublishMedia 回中心扣媒体发文费(中心按 model/resource 核真实底价,不信节点上报的 baseCents)。
// baseCents 仅作无 resource_id 时的兼容兜底;retailCents=节点本地【实扣客户的零售价】,中心据此核销预扣池,
// 保证「池核销额==节点本地客户扣额」消除价表漂移(retailCents<=0 时中心回落重算)。中心按 ref 幂等,安全重试。
func (c *FedClient) PublishMedia(providerID int64, modelID int, resourceID, baseCents, retailCents, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/media/publish",
		map[string]any{"provider_id": providerID, "model_id": modelID, "resource_id": resourceID, "base_cents": baseCents, "retail_cents": retailCents, "ref_id": refID}, nil)
}

// BuyCredits 用中心余额按平台兑换率购买算力值。
func (c *FedClient) BuyCredits(credits int64) error {
	return c.do(http.MethodPost, "/api/v1/node/buy-credits", map[string]any{"credits": credits}, nil)
}

// ── 提现(节点代理把差价分账收益从中心钱包提现;中心创建 pending,中心超管审批)─────────────

// Earnings 取本节点代理在中心的【可提现收益】(差价分账 − 已占用提现,分)。展示/预检用。
func (c *FedClient) Earnings() (int64, error) {
	var out struct {
		AvailableCents int64 `json:"available_cents"`
	}
	if err := c.do(http.MethodGet, "/api/v1/node/earnings", nil, &out); err != nil {
		return 0, err
	}
	return out.AvailableCents, nil
}

// Withdrawals 取本节点代理在中心的提现记录(原样 JSON 透传,与中心 /agent/withdrawals 同形 {items,total})。
// 节点 admin 端点直接转发给前端,避免在 node 包复刻 Withdrawal 结构、中心加字段节点无感知。
func (c *FedClient) Withdrawals(page, pageSize int) (json.RawMessage, error) {
	var raw json.RawMessage
	path := fmt.Sprintf("/api/v1/node/withdrawals?page=%d&page_size=%d", page, pageSize)
	if err := c.do(http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// RequestWithdrawal 节点代理向中心发起提现(中心锁钱包行串行 + 锁内重算可提现收益校验,防超提套现)。
// 中心业务错误(4xx,如「可提现收益不足」)剥出原话回传,便于节点前端直接展示;传输层失败标注「无法连接中心」。
func (c *FedClient) RequestWithdrawal(amountCents int64) error {
	status, err := c.doOnce(http.MethodPost, "/api/v1/node/withdrawals",
		map[string]any{"amount_cents": amountCents}, nil)
	if err == nil {
		return nil
	}
	if status == 0 {
		return fmt.Errorf("无法连接中心:%w", err) // 传输层失败(未拿到响应)
	}
	return errors.New(extractCentralError(err.Error())) // 中心业务错误:剥出 body 里的中文原话
}

// extractCentralError 从 do/doOnce 包装的错误串(形如 `central POST <path>: 400 {"error":"…"}`)里剥出
// 中心响应体 {"error":"…"} 的原话;无法解析则回退原串。用于把中心业务错误(4xx)的中文文案透传前端。
func extractCentralError(wrapped string) string {
	i := strings.IndexByte(wrapped, '{')
	if i < 0 {
		return wrapped
	}
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(wrapped[i:]), &body) == nil && strings.TrimSpace(body.Error) != "" {
		return body.Error
	}
	return wrapped
}

// RechargeResult 节点向中心发起充值的结果。订单落中心库,节点据 order_no 轮询/查单。
// ExpireAt/PaidAt 为中心下发的 RFC3339 字符串(可空),前端倒计时/展示直接用,节点不再二次解析。
type RechargeResult struct {
	OrderNo  string `json:"order_no"`
	PayURL   string `json:"pay_url"`
	FormHTML string `json:"form_html"`
	ExpireAt string `json:"expire_at"`
}

// RechargeOrderStatusResult 节点查充值订单状态结果(经中心)。
type RechargeOrderStatusResult struct {
	OrderNo     string `json:"order_no"`
	Status      string `json:"status"`
	AmountCents int64  `json:"amount_cents"`
	PaidAt      string `json:"paid_at"`
	ExpireAt    string `json:"expire_at"`
}

// Recharge 向中心发起充值,返回订单号 + 支付信息(节点据此展示收银台 + 轮询)。
func (c *FedClient) Recharge(amountCents int64, method string) (*RechargeResult, error) {
	var out RechargeResult
	if err := c.do(http.MethodPost, "/api/v1/node/recharge",
		map[string]any{"amount_cents": amountCents, "method": method}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RechargeOrderStatus 查中心充值订单状态。sync=true 触发中心主动查单兜底回调丢失(「我已完成支付」);否则只读状态(轮询)。
func (c *FedClient) RechargeOrderStatus(orderNo string, sync bool) (*RechargeOrderStatusResult, error) {
	var out RechargeOrderStatusResult
	if err := c.do(http.MethodPost, "/api/v1/node/recharge/order-status",
		map[string]any{"order_no": orderNo, "sync": sync}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PaymentMethodInfo 中心已启用的支付方式(与 portal/agent 的 ListEnabledMethods 同源)。
type PaymentMethodInfo struct {
	Method      string `json:"method"`
	DisplayName string `json:"display_name"`
	Channel     string `json:"channel"`
}

// PaymentMethods 拉取中心【已启用且通道已配置】的支付方式,供节点收银台只展示中心实际开通的方式(不再硬编码全集)。
func (c *FedClient) PaymentMethods() ([]PaymentMethodInfo, error) {
	var out struct {
		Items []PaymentMethodInfo `json:"items"`
	}
	if err := c.do(http.MethodGet, "/api/v1/node/payment-methods", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// Refund 冲销一次计量(kind: article|image|metric|media|image_annotate,与扣费命名空间对称)。
// 中心 RefundByRef 按 ref 幂等(已退则跳过),故用 doIdempotent 安全重试(不会重复退)。
func (c *FedClient) Refund(kind string, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/refund",
		map[string]any{"kind": kind, "ref_id": refID}, nil)
}

// AllocateToCustomer 节点给客户充值:回中心 1:1 扣代理中心额度并转入代理预扣池(硬拒绝、不透支)。
// 中心按 (node{license}:grant, refID) 幂等,故用 doIdempotent 安全重试(不会重复扣代理)。
// 代理中心额度不足返回错误(中心回 402)。
func (c *FedClient) AllocateToCustomer(credits, cents, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/customer/alloc",
		map[string]any{"credits": credits, "cents": cents, "ref_id": refID}, nil)
}

// GrantRefund 撤销一次给客户的充值(节点本地入账失败的 saga 回滚):回中心扣回预扣池 + 退回代理额度。
// 中心按同 ref 幂等。
func (c *FedClient) GrantRefund(credits, cents, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/customer/grant-refund",
		map[string]any{"credits": credits, "cents": cents, "ref_id": refID}, nil)
}

// ReclaimDeletedCustomer 删除节点客户时把其本地剩余余额/算力(全额=代理预扣池出资)退回代理:回中心扣回
// 预扣池 + 退回代理中心钱包/算力。语义同 GrantRefund(均落 ReleaseNodePrepaid),但用专属 refType
// (node{license}:delete_reclaim)与全新 refID,与「充值回滚」审计命名空间隔离。中心按同 ref 幂等,
// doIdempotent 安全重试 / 启动对账续做不会重复退代理。
func (c *FedClient) ReclaimDeletedCustomer(credits, cents, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/customer/reclaim",
		map[string]any{"credits": credits, "cents": cents, "ref_id": refID}, nil)
}

// ConvertCredits 节点客户用余额兑算力:回中心在代理预扣池内按【中心权威兑换率】把 cents 折成算力
// (价值守恒、不动代理中心额度),返回折得的算力值 Y。中心按 (node{license}:convert, refID) 幂等,
// doIdempotent 安全重试(响应丢失重试返回同一 Y,池不二次动)。池余额不足中心回 402。
func (c *FedClient) ConvertCredits(cents, refID int64) (int64, error) {
	var out struct {
		Credits int64 `json:"credits"`
	}
	if err := c.doIdempotent(http.MethodPost, "/api/v1/node/credit/convert",
		map[string]any{"cents": cents, "ref_id": refID}, &out); err != nil {
		return 0, err
	}
	return out.Credits, nil
}

// ConvertRefund 撤销一次池内兑换(节点本地入账失败的 saga 回滚):中心扣回 pool_credits、补回 pool_cents。
// 中心按同 ref 幂等。
func (c *FedClient) ConvertRefund(cents, credits, refID int64) error {
	return c.doIdempotent(http.MethodPost, "/api/v1/node/credit/convert-refund",
		map[string]any{"cents": cents, "credits": credits, "ref_id": refID}, nil)
}

// AmnestySeed 一次性赦免:把节点存量本地客户余额合计上报中心,写入代理预扣池而不补扣代理。
// 中心按 license 幂等(只认一次),故普通 do 即可。
func (c *FedClient) AmnestySeed(credits, cents int64) error {
	return c.do(http.MethodPost, "/api/v1/node/customer/amnesty",
		map[string]any{"credits": credits, "cents": cents}, nil)
}

// SignupGiftInfo 本节点所属代理的「新客自费赠送」设置(中心权威)+ 展示用余量。
type SignupGiftInfo struct {
	Enabled         int8  `json:"enabled"`          // 1=开启自费赠送(从代理中心额度扣) 0=关(回落平台赠送)
	Credits         int64 `json:"credits"`          // 每个新客户赠送的算力值
	AgentCredits    int64 `json:"agent_credits"`    // 代理中心算力余量(判断是否够送)
	PlatformDefault int64 `json:"platform_default"` // 关闭时回落的平台默认赠送量
	MaxCredits      int64 `json:"max_credits"`      // 单笔赠送上界
}

// SignupGift 取本节点代理的「新客自费赠送」设置(中心权威)。
func (c *FedClient) SignupGift() (*SignupGiftInfo, error) {
	var info SignupGiftInfo
	if err := c.do(http.MethodGet, "/api/v1/node/signup-gift", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// SaveSignupGift 写本节点代理的「新客自费赠送」设置(中心权威,中心做校验)。
func (c *FedClient) SaveSignupGift(enabled int8, credits int64) error {
	return c.do(http.MethodPut, "/api/v1/node/signup-gift",
		map[string]any{"enabled": enabled, "credits": credits}, nil)
}

// Report 上报节点内容统计(元数据)到中心。
func (c *FedClient) Report(st ContentStats) error {
	return c.do(http.MethodPost, "/api/v1/node/report", st, nil)
}

// FetchPricing 拉取本节点所属代理的定价规则(媒体差价 + 算力档),供节点本地算客户加价。
// out 由 app 层解码成 pricing 类型(node 包不依赖 pricing,避环)。
func (c *FedClient) FetchPricing(out any) error {
	return c.do(http.MethodGet, "/api/v1/node/pricing-rules", nil, out)
}

// FetchSystemPrompts 拉取中心「模板中心」系统模板(含正文)到节点,供节点本地生成 + 节点企业客户拉取。
// out 由 handler 层解码成 {templates:[]prompt.Template}(node 包不依赖 prompt,避环)。
func (c *FedClient) FetchSystemPrompts(out any) error {
	return c.do(http.MethodGet, "/api/v1/node/prompt-templates", nil, out)
}

// FetchArticleRewritePrompt fetches the platform-managed article rewrite
// prompt. knownVersion lets the center omit the protected content when the
// node already has the current version.
func (c *FedClient) FetchArticleRewritePrompt(knownVersion int, out any) error {
	path := fmt.Sprintf("/api/v1/node/article-rewrite-prompt?version=%d", knownVersion)
	return c.do(http.MethodGet, path, nil, out)
}

// FetchArticleConversionPrompts incrementally fetches platform-managed
// conversion prompts. The center returns only keys whose versions differ.
func (c *FedClient) FetchArticleConversionPrompts(knownVersions map[string]int, out any) error {
	q := url.Values{}
	for key, version := range knownVersions {
		if version > 0 {
			q.Set(key, strconv.Itoa(version))
		}
	}
	path := "/api/v1/node/article-conversion-prompts"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return c.do(http.MethodGet, path, nil, out)
}

// GetCustomerPricing 拉取本节点代理「对客户差价」配置(供节点本地编辑页展示)。
func (c *FedClient) GetCustomerPricing(out any) error {
	return c.do(http.MethodGet, "/api/v1/node/customer-pricing", nil, out)
}

// FetchNodeAnnouncements 拉取中心「node_agents 受众」生效公告(中心→独立部署节点代理广播)。
// out 由 handler 层解码成 {items:[]announcement.Announcement}(node 包不依赖 announcement,避环)。
func (c *FedClient) FetchNodeAnnouncements(out any) error {
	return c.do(http.MethodGet, "/api/v1/node/announcements", nil, out)
}

// SaveCustomerPricing 把节点本地编辑的「对客户差价」回写中心(中心为权威 + 分账一致)。
// 中心保存后返回该代理最新的定价规则(rules/prices),节点据此即时 ImportForNode,无需等周期同步。
func (c *FedClient) SaveCustomerPricing(body, out any) error {
	return c.do(http.MethodPut, "/api/v1/node/customer-pricing", body, out)
}

// RedeemImpersonate 节点用一次性 ticket 回中心兑换"代入"授权。
// 中心校验 ticket 未用/未过期且绑定的代理与本节点 license 一致(X-Node-License 在 do 内携带),
// 通过即返回 ok;节点据此在本地签发节点超管会话。失败返回 error(ticket 无效/越权/已用)。
func (c *FedClient) RedeemImpersonate(ticket string) error {
	return c.do(http.MethodPost, "/api/v1/node/impersonate/redeem",
		map[string]any{"ticket": strings.TrimSpace(ticket)}, nil)
}

// LatestRelease 检查中心最新发布包(更新检查)。
type LatestRelease struct {
	Available   bool   `json:"available"`
	Version     string `json:"version"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Target      string `json:"target"`
	Changelog   string `json:"changelog"` // 对外更新内容(中心 fed 下发),节点更新页展示
	DownloadURL string `json:"download_url"`
}

func (c *FedClient) ReleaseLatest(currentVersion string) (*LatestRelease, error) {
	var r LatestRelease
	if err := c.do(http.MethodGet, "/api/v1/node/release/latest?version="+url.QueryEscape(currentVersion), nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// DownloadRelease 从中心流式下载指定版本发布包到 w;onProgress(可空)按 (已下载, 总大小) 回调(总大小未知时为 0)。
// 用 aiHTTP(无固定超时,靠 ctx 控制)——发布包通常数十~上百 MB。
func (c *FedClient) DownloadRelease(ctx context.Context, version string, w io.Writer, onProgress func(downloaded, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/node/release/"+url.PathEscape(version)+"/download", nil)
	if err != nil {
		return err
	}
	req.Header.Set(headerNodeLicense, c.license)
	resp, err := c.aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("central download release %s: %d %s", version, resp.StatusCode, truncate(string(data), 200))
	}
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}

// ── pybrowser 静态分发(节点运行期从中心拉取预置浏览器子进程包,决策#4)──────────
//
// 端点受中心 NodeLicense 中间件保护:鉴权用 X-Node-License 头(非 Bearer),由 getStream 统一携带。

// DownloadPyBrowser 从中心流式下载预置 pybrowser 分发包(tar.gz)到 w(带 X-Node-License)。
// onProgress(可空)按 (已下载, 总大小) 回调,总大小未知时为 0;供运维面展示拉取进度。
func (c *FedClient) DownloadPyBrowser(ctx context.Context, w io.Writer, onProgress func(received, total int64)) error {
	return c.getStreamProgress(ctx, "/api/v1/node/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz", w, onProgress)
}

// PyBrowserSHA256 拉取期望 sha256(文本)用于下载后校验。文件可能是 "<hex>  filename" 形式,取首段。
func (c *FedClient) PyBrowserSHA256(ctx context.Context) (string, error) {
	var buf bytes.Buffer
	if err := c.getStream(ctx, "/api/v1/node/dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz.sha256", &buf); err != nil {
		return "", err
	}
	fields := strings.Fields(strings.TrimSpace(buf.String()))
	if len(fields) == 0 {
		return "", nil
	}
	return fields[0], nil
}

// getStream 公共流式 GET(base+path、打 X-Node-License 头、aiHTTP 无固定超时靠 ctx)。
// 仿 DownloadRelease,但端点用 license 头鉴权(不是 Bearer)。
func (c *FedClient) getStream(ctx context.Context, path string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set(headerNodeLicense, c.license)
	resp, err := c.aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("central dist %s: %d %s", path, resp.StatusCode, truncate(string(data), 200))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// getStreamProgress 同 getStream,但按 Content-Length 分块回调进度(供 pybrowser 等数十~上百 MB
// 大产物拉取时展示字节进度)。鉴权同样走 X-Node-License;onProgress 可空。
func (c *FedClient) getStreamProgress(ctx context.Context, path string, w io.Writer, onProgress func(received, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set(headerNodeLicense, c.license)
	resp, err := c.aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("central dist %s: %d %s", path, resp.StatusCode, truncate(string(data), 200))
	}
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}

// ── 独立部署数据迁移(节点拉取中心的企业客户数据)──────────────────────────────

// MigratableTenant 中心返回的「本代理名下可迁移企业」。
type MigratableTenant struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ListMigratableTenants 拉取本节点所属代理名下、尚未迁出的企业客户列表。
func (c *FedClient) ListMigratableTenants() ([]MigratableTenant, error) {
	var out []MigratableTenant
	if err := c.do(http.MethodGet, "/api/v1/node/migration/tenants", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ExportTenants 向中心请求导出选定企业数据(tar.gz),流式写到 w。
// 用 aiHTTP(无固定超时,靠 ctx 控制)——大企业数据包可能较大耗时。
func (c *FedClient) ExportTenants(ctx context.Context, tenantIDs []int64, w io.Writer) error {
	b, err := json.Marshal(map[string]any{"tenant_ids": tenantIDs})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/node/migration/export", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerNodeLicense, c.license)
	resp, err := c.aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("central migration export: %d %s", resp.StatusCode, truncate(string(data), 300))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// MarkMigrated 导入对账通过后回执中心,把这些企业标为已迁出(中心只读 + 禁登录)。
func (c *FedClient) MarkMigrated(tenantIDs []int64) error {
	return c.do(http.MethodPost, "/api/v1/node/migration/mark-migrated", map[string]any{"tenant_ids": tenantIDs}, nil)
}

// ── 媒体广场:节点订单回调回流(中心攒事件,节点拉取应用)────────────────────────

// NodeCallbackEvent 中心转发给节点的一条媒体回调事件(已解密,无供应商密钥)。
type NodeCallbackEvent struct {
	ID           int64  `json:"id"`
	ProviderID   int64  `json:"provider_id"`
	LocalOrderID int64  `json:"local_order_id"`
	Event        string `json:"event"`
	StatusCode   int    `json:"status_code"`
	Detail       string `json:"detail"`
}

// PullMediaCallbacks 拉取中心攒下的本节点订单回调事件(命名空间订单的供应商回调只打中心,经此回流)。
func (c *FedClient) PullMediaCallbacks() ([]NodeCallbackEvent, error) {
	var out struct {
		Items []NodeCallbackEvent `json:"items"`
	}
	if err := c.do(http.MethodPost, "/api/v1/node/media/callbacks/pull", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// AckMediaCallbacks 回执已应用的事件 id,中心据此标记已投递。
func (c *FedClient) AckMediaCallbacks(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return c.do(http.MethodPost, "/api/v1/node/media/callbacks/ack", map[string]any{"ids": ids}, nil)
}
