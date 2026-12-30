// Package llm 业务层 LLM 服务:负责从 apiprovider 选 driver 并封装 SSE 心跳/超时。
//
// 设计参考 sale-server:
//   - 单流最长 240s(覆盖几千字中文长文回复)
//   - SSE 心跳 15s,防 nginx/浏览器中间层 60s 断开
//   - 流中错误已有内容时降级为正常完成(partial=true)
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/infra/tenantqueue"
)

const (
	// StreamMaxDuration 单流最长时长。
	// 取 240s:覆盖几千字长文生成(中文长文 LLM 端常需 160-200s),给网络/RAG/prompt 构造留足余量,
	// 避免长文在末尾被流超时硬切;比此前 180s 更稳。
	StreamMaxDuration = 240 * time.Second
	// HeartbeatInterval SSE 心跳间隔。
	HeartbeatInterval = 15 * time.Second
)

type streamClient interface {
	ChatStream(context.Context, infrallm.ChatRequest, func(infrallm.StreamChunk)) error
}

// Service 业务层 LLM 服务。
type Service struct {
	providers       *apiprovider.Service
	central         CentralProxy // 非 nil(独立节点)时 LLM 调用代理到中心
	newStreamClient func(baseURL, apiKey, model string) streamClient
	// tenantQueue serializes every text-model call for one enterprise. The
	// article pipeline holds the same lease across draft/rewrite/summary, while
	// standalone calls (title analysis and image prompt enhancement) acquire it
	// per call. Different tenants remain fully parallel.
	tenantQueue *tenantqueue.Coordinator
	// modelResolver 把 tenantID 解析成企业选定的 LLM 模型(organizations.llm_provider_id);
	// 返回 0=用平台默认。由 app 层注入(读 organizations 表)。中心与节点都用它:
	// 中心 → 本地 SelectByID 履约;节点 → 解析后放进 CentralChatReq.ProviderID 透传中心履约。
	modelResolver func(tenantID int64) int64
}

func NewService(p *apiprovider.Service) *Service {
	return &Service{
		providers: p,
		newStreamClient: func(baseURL, apiKey, model string) streamClient {
			return infrallm.New(baseURL, apiKey, model)
		},
	}
}

func (s *Service) SetTenantQueue(q *tenantqueue.Coordinator) { s.tenantQueue = q }

// SetModelResolver 注入「企业选定模型」解析器(读 organizations.llm_provider_id)。
// 可不注入(恒用平台默认)。解析结果 0=平台默认;>0=企业选定的 provider id。
func (s *Service) SetModelResolver(f func(tenantID int64) int64) { s.modelResolver = f }

// effectivePreferredProvider 解析本次应优先使用的 LLM provider id:
// 显式 PreferredProviderID 优先(中心服务节点请求时 node 传入);否则按 TenantID 经 modelResolver
// 解析企业选定模型;都没有则 0(平台默认)。
func (s *Service) effectivePreferredProvider(req ChatReq) int64 {
	if req.PreferredProviderID > 0 {
		return req.PreferredProviderID
	}
	if s.modelResolver != nil && req.TenantID > 0 {
		return s.modelResolver(req.TenantID)
	}
	return 0
}

// pickProvider 选本次 LLM 调用的 provider(仅本地中心模式用;节点模式走 central 代理)。
// 优先企业选定模型(SelectByID);被删/禁用则回落平台默认池(SelectActive),
// 实现"所选模型被平台下线时自动切回默认"。
func (s *Service) pickProvider(req ChatReq) (*apiprovider.Provider, string, error) {
	if req.CaptchaSolve {
		// 验证码识别:用勾了「验证码识别」的多模态 provider;找不到报错(调用方回落人工兜底)。
		return s.providers.SelectCaptchaLLM()
	}
	if req.Multimodal {
		// 看图任务必须用多模态模型;无多模态模型则报错,绝不回落纯文本模型。
		return s.providers.SelectMultimodalLLM()
	}
	if pid := s.effectivePreferredProvider(req); pid > 0 {
		if p, key, err := s.providers.SelectByID(pid, apiprovider.KindLLM); err == nil {
			return p, key, nil
		}
		// 所选模型被删/禁用 → 回落平台默认池(不报错,静默切换)
	}
	return s.providers.SelectActive(req.TenantID, apiprovider.KindLLM)
}

// resolveMaxTokens 计算本次调用最终下发的 max_tokens。
//
// 单一口径:provider 配置的 MaxTokens(api_providers.max_tokens)是该模型的【权威输出上限】。
//   - 调用方未指定(reqMax<=0)→ 用 provider 配置值(这是绝大多数调用点的路径:不再硬编码);
//   - 调用方指定了(如文章一次成稿/AI 拓词按规模自适应)→ 不得超过 provider 配置值(provider>0 时封顶),
//     从源头杜绝 max_tokens 超过模型真实输出上限被供应商「超出输出上限」整单拒绝;
//   - provider 未配置(=0)→ 用调用方值;两者都为 0 → 0(底层 max_tokens,omitempty 省略,用供应商 API 默认)。
func resolveMaxTokens(reqMax, providerMax int) int {
	eff := reqMax
	if eff <= 0 {
		eff = providerMax
	}
	if providerMax > 0 && eff > providerMax {
		eff = providerMax
	}
	if eff < 0 {
		eff = 0
	}
	return eff
}

// SetCentral 注入中心代理(仅独立节点启动时调用)。开启后 Completion/Stream 走中心,
// 用中心的 key/池执行——node 本地 provider 池为空,且不允许代理自带 key 绕过中心计费。
func (s *Service) SetCentral(c CentralProxy) { s.central = c }

// CentralChatReq 代理到中心的精简请求(不含 tenant:中心恒用平台池)。
type CentralChatReq struct {
	Messages    []infrallm.Message
	Temperature float64
	MaxTokens   int
	Model       string
	// ProviderID 企业选定的**中心** LLM provider id(节点把本地 org 选的中心 provider id 透传给中心);
	// >0 时中心按它 SelectByID 履约(被删/禁用回落中心默认池);0=中心按默认池选。
	ProviderID int64
	// Multimodal=true 时中心必须用多模态模型(图片标注等看图任务);忽略 ProviderID。
	Multimodal bool
	BillAction string // 计费动作(article/image/metric);非空时中心 serve-time 幂等强制扣费
	BillRefID  int64  // 计费 ref(生成会话级稳定 id)
	// 密文模板透传(节点防复刻):见 ChatReq 同名字段。节点经此把密文模板+变量送中心解密+插值。
	EncTemplate  string
	TemplateVars map[string]string
}

// CentralProxy 节点模式把 LLM 调用代理到中心。在 llm 包定义、app 层用 FedClient 实现并注入,
// 避免 llm→node 反向依赖。
type CentralProxy interface {
	Completion(ctx context.Context, req CentralChatReq) (*infrallm.ChatResponse, error)
	// StreamRaw 把中心 SSE 的每个 data payload(已是 {"delta":...}/{"finish":...}/[DONE])回调给上层。
	StreamRaw(ctx context.Context, req CentralChatReq, onPayload func(payload string)) error
}

// ChatReq 业务层 chat 请求。
type ChatReq struct {
	TenantID    int64
	Messages    []infrallm.Message
	Temperature float64
	MaxTokens   int
	Model       string // 可选;空则用 provider 默认
	// PreferredProviderID 显式指定本次用哪个 LLM provider(api_providers.id,平台公共池)。
	// >0 时优先用它(SelectByID,失败回落平台默认池)。中心服务节点请求时由 node 传入的
	// provider_id 落到这里;本地客户路径一般留 0,由 modelResolver 按 TenantID 解析企业选定模型。
	PreferredProviderID int64
	// Multimodal=true 时本次调用必须用**多模态**模型(可看图,用于图片标注/智能选图);
	// 选 SelectMultimodalLLM(无多模态模型则报错,绝不回落纯文本模型——文本模型看不了图)。
	// 优先级最高:置 true 时忽略 PreferredProviderID / 企业选定模型。
	Multimodal bool
	// CaptchaSolve=true 时用勾了「验证码识别」的多模态 provider(SelectCaptchaLLM);本地模式优先于 Multimodal。
	// 节点中心代理模式下按 Multimodal 走中心默认多模态模型(中心不区分是否验证码,退化仍可看图,不引入 latent bug)。
	CaptchaSolve bool
	// 计费(仅节点中心代理用):非空时中心 serve-time 按 (BillAction, BillRefID) 幂等强制扣代理算力,
	// 没付费就不给服务——根治节点直接打 /node/llm/* 白嫖。BillRefID 须是「生成会话」级稳定 id
	// (文章 id 生成期未知,故用会话 id),与节点侧客户扣费/退款同 ref 去重。
	BillAction string
	BillRefID  int64
	// 密文模板透传(节点防复刻):非空时表示 system 模板正文是中心 master_key 密文,节点解不开。
	// 节点把 EncTemplate(base64 密文)+ TemplateVars(插值变量)随调用送中心,中心解密+插值后前置到 system message。
	// 仅节点中心代理路径有意义(本地直跑会忽略——本地模板恒明文,不会置此字段)。
	EncTemplate  string
	TemplateVars map[string]string
}

// HasCentral 当前是否节点中心代理模式(本地无 provider 池,LLM 走中心)。供上层在 SelectActive 失败时降级。
func (s *Service) HasCentral() bool { return s.central != nil }

// Completion 同步调用。
func (s *Service) Completion(ctx context.Context, req ChatReq) (*infrallm.ChatResponse, error) {
	lease, err := s.tenantQueue.Acquire(ctx, req.TenantID)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	ctx = lease.Context(ctx)
	if s.central != nil {
		return s.central.Completion(ctx, CentralChatReq{
			Messages: req.Messages, Temperature: req.Temperature, MaxTokens: req.MaxTokens, Model: req.Model,
			ProviderID: s.effectivePreferredProvider(req), Multimodal: req.Multimodal,
			BillAction: req.BillAction, BillRefID: req.BillRefID,
			EncTemplate: req.EncTemplate, TemplateVars: req.TemplateVars,
		})
	}
	provider, key, err := s.pickProvider(req)
	if err != nil {
		return nil, err
	}
	client := infrallm.New(provider.BaseURL, key, firstNonEmpty(req.Model, provider.Model))
	return client.ChatCompletion(ctx, infrallm.ChatRequest{
		Model:       firstNonEmpty(req.Model, provider.Model),
		Messages:    req.Messages,
		Temperature: req.Temperature,
		MaxTokens:   resolveMaxTokens(req.MaxTokens, provider.MaxTokens),
	})
}

// GenerateText 简单封装:把一段 prompt 当 user message 发出去,返回纯文本。
//
// 适用于 AI 生成关键词/转化目标/提示词模板 等"一次性"调用,温度默认 0.5;
// max_tokens 不再硬编码,传 0 表示「按所选模型在 api_providers.max_tokens 配置的输出上限走」。
func (s *Service) GenerateText(ctx context.Context, tenantID int64, prompt string) (string, error) {
	// maxTokens 传 0:统一从所选模型的 provider 配置取单次输出上限(见 resolveMaxTokens),
	// 不在调用点散落硬编码;provider 未配置(=0)时退化为供应商 API 默认上限。
	return s.GenerateTextWith(ctx, tenantID, prompt, 0.5, 0)
}

// GenerateTextWith 同 GenerateText,但可指定温度与 MaxTokens(供需要更高多样性/更长输出的场景,
// 如 AI 拓词用更高温度产更丰富、不雷同的长尾词)。temperature<=0 回落 0.5;
// maxTokens<=0 表示「按 provider 配置的输出上限走」(原样下传,由 resolveMaxTokens 解析)。
func (s *Service) GenerateTextWith(ctx context.Context, tenantID int64, prompt string, temperature float64, maxTokens int) (string, error) {
	if prompt == "" {
		return "", errors.New("empty prompt")
	}
	if temperature <= 0 {
		temperature = 0.5
	}
	// maxTokens<=0 不回落硬编码值:原样下传,由 Completion→resolveMaxTokens 用所选 provider
	// 配置的输出上限(provider 也未配置时才退化到供应商 API 默认)。
	resp, err := s.Completion(ctx, ChatReq{
		TenantID:    tenantID,
		Messages:    []infrallm.Message{{Role: "user", Content: prompt}},
		Temperature: temperature,
		MaxTokens:   maxTokens,
	})
	if err != nil {
		return "", err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return "", errors.New("LLM 返回为空")
	}
	switch v := resp.Choices[0].Message.Content.(type) {
	case string:
		return v, nil
	default:
		// 多模态消息内容是数组;退而拼成 JSON 字符串透传给上层。
		return fmt.Sprintf("%v", v), nil
	}
}

// defaultAnnotateInstruction 图片标注的默认指令(要求严格 JSON 输出)。
const defaultAnnotateInstruction = `请仔细观察这张图片,用中文输出严格 JSON(不要解释、不要 ` + "```" + ` 围栏):
{"description":"一句话描述图片的主要内容、场景、风格与主色调","tags":["标签1","标签2"]}
其中 tags 为 3-8 个可用于检索的关键词(主体 / 场景 / 风格 / 色调 / 适用行业等)。`

// AnnotateImage 用**多模态**模型给一张图片生成标注(自然语言描述 + 标签),用于「按标注智能选图」。
//
// imageURL 必须是多模态模型可访问的 URL(公网可达的 http(s) 链接或 data: base64 URL)。
// instruction 为空时用默认指令(要求输出 {description, tags} JSON)。
// 需平台配置了多模态模型(api_providers.multimodal=1),否则返回明确错误。
func (s *Service) AnnotateImage(ctx context.Context, tenantID int64, imageURL, instruction string) (string, []string, error) {
	if strings.TrimSpace(imageURL) == "" {
		return "", nil, errors.New("image url required")
	}
	if strings.TrimSpace(instruction) == "" {
		instruction = defaultAnnotateInstruction
	}
	// OpenAI 兼容的多模态消息:content 为 [{type:text}, {type:image_url}] 数组。
	content := []any{
		map[string]any{"type": "text", "text": instruction},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": imageURL}},
	}
	resp, err := s.Completion(ctx, ChatReq{
		TenantID:    tenantID,
		Multimodal:  true,
		Messages:    []infrallm.Message{{Role: "user", Content: content}},
		Temperature: 0.3,
		MaxTokens:   0, // 0=按多模态 provider 配置的输出上限走(标注输出短,不需要硬编码)
	})
	if err != nil {
		return "", nil, err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return "", nil, errors.New("多模态模型返回为空")
	}
	desc, tags := parseAnnotation(contentToText(resp.Choices[0].Message.Content))
	if desc == "" && len(tags) == 0 {
		return "", nil, errors.New("多模态模型未返回有效标注")
	}
	return desc, tags, nil
}

// SolveGridCaptcha 用「验证码识别」多模态模型判定九宫格里哪些格子符合描述(字节 semantic_reasoning 等)。
//
// gridImageDataURL:整块九宫格截图的 data:base64 URL(含所有格子);description:验证码要求的自然语言
// 描述(如「可以在天空中观察到的东西」);cellCount:格子总数(通常 9)。
// 返回匹配格子序号(1-based,左→右、上→下);合法的「无匹配」返回空切片。
// 无可用识别模型 / 模型返回不可解析 → error,调用方(Python 执行器)据此回落人工兜底。
// **只做识别不做执行**:点选/拖拽/过行为风控由 Python 侧负责。
func (s *Service) SolveGridCaptcha(ctx context.Context, gridImageDataURL, description string, cellCount int) ([]int, error) {
	if strings.TrimSpace(gridImageDataURL) == "" {
		return nil, errors.New("grid image required")
	}
	if strings.TrimSpace(description) == "" {
		return nil, errors.New("captcha description required")
	}
	if cellCount <= 0 {
		cellCount = 9
	}
	instruction := fmt.Sprintf(`这是一张 %d 宫格验证码图片,格子从左到右、从上到下编号 1 到 %d。
任务:选出所有满足「%s」的格子。
只输出严格 JSON(不要解释、不要代码围栏):{"cells":[编号,...]}。
若没有任何格子满足,输出 {"cells":[]}。`, cellCount, cellCount, description)
	content := []any{
		map[string]any{"type": "text", "text": instruction},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": gridImageDataURL}},
	}
	resp, err := s.Completion(ctx, ChatReq{
		CaptchaSolve: true,
		Multimodal:   true, // 节点中心代理模式据此走中心多模态;本地模式 CaptchaSolve 优先
		Messages:     []infrallm.Message{{Role: "user", Content: content}},
		Temperature:  0, // 判定题要确定性,不要发散
	})
	if err != nil {
		return nil, err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return nil, errors.New("验证码识别模型返回为空")
	}
	cells, ok := parseCaptchaCells(contentToText(resp.Choices[0].Message.Content), cellCount)
	if !ok {
		return nil, errors.New("验证码识别模型输出无法解析")
	}
	return cells, nil
}

// parseCaptchaCells 从模型输出抽 {"cells":[...]};cells 必须存在且每项都在 1..cellCount。
// 第二返回值区分「合法空匹配 []」与缺字段、类型错误、越界等协议错误;重复编号可安全去重。
func parseCaptchaCells(raw string, cellCount int) ([]int, bool) {
	raw = strings.TrimSpace(raw)
	i := strings.Index(raw, "{")
	j := strings.LastIndex(raw, "}")
	if i < 0 || j <= i || cellCount <= 0 {
		return nil, false
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw[i:j+1]), &envelope); err != nil {
		return nil, false
	}
	cellsRaw, exists := envelope["cells"]
	if !exists || string(cellsRaw) == "null" {
		return nil, false
	}
	var values []json.RawMessage
	if err := json.Unmarshal(cellsRaw, &values); err != nil {
		return nil, false
	}
	seen := make(map[int]bool, len(values))
	cells := make([]int, 0, len(values))
	for _, value := range values {
		var c int
		if err := json.Unmarshal(value, &c); err != nil || c < 1 || c > cellCount {
			return nil, false
		}
		if !seen[c] {
			seen[c] = true
			cells = append(cells, c)
		}
	}
	return cells, true
}

// contentToText 把(可能是 string 或多模态数组的)消息内容转成纯文本。
func contentToText(c any) string {
	if c == nil {
		return ""
	}
	if str, ok := c.(string); ok {
		return str
	}
	return fmt.Sprintf("%v", c)
}

// parseAnnotation 从模型输出里抽出 {description, tags};容错:抽不出 JSON 时把整段当 description。
func parseAnnotation(raw string) (string, []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	// 去 ``` 围栏 + 截到首个 { … 末个 }
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			var out struct {
				Description string   `json:"description"`
				Tags        []string `json:"tags"`
			}
			if json.Unmarshal([]byte(raw[i:j+1]), &out) == nil {
				desc := strings.TrimSpace(out.Description)
				tags := make([]string, 0, len(out.Tags))
				for _, t := range out.Tags {
					if t = strings.TrimSpace(t); t != "" {
						tags = append(tags, t)
					}
				}
				if desc != "" || len(tags) > 0 {
					return desc, tags
				}
			}
		}
	}
	// 兜底:整段作为描述(截断防超长)。
	if len(raw) > 1000 {
		raw = raw[:1000]
	}
	return raw, nil
}

// StreamWriter SSE 输出抽象;gin handler 实现 Write/Flush/Done。
type StreamWriter interface {
	WriteChunk(data string) error
	Flush()
	Done() <-chan struct{}
}

type StreamError struct {
	Message      string
	Code         string
	NonRetryable bool
}

func (e *StreamError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Code)
	}
	return e.Message
}

type streamTextWriter struct {
	text strings.Builder
	err  error
}

func (*streamTextWriter) Flush()                {}
func (*streamTextWriter) Done() <-chan struct{} { return nil }

func (writer *streamTextWriter) WriteChunk(data string) error {
	data = strings.TrimSpace(data)
	if writer.err != nil || data == "" || data == "[DONE]" || strings.HasPrefix(data, ":") {
		return nil
	}
	var chunk struct {
		Delta     string `json:"delta"`
		Finish    string `json:"finish"`
		Partial   bool   `json:"partial"`
		Error     string `json:"error"`
		Code      string `json:"code"`
		Retryable *bool  `json:"retryable"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		writer.err = fmt.Errorf("llm stream invalid JSON: %w", err)
		return nil
	}
	switch {
	case chunk.Partial:
		writer.err = fmt.Errorf("llm stream interrupted (%s)", firstNonEmpty(chunk.Finish, "unknown"))
	case chunk.Error != "":
		if chunk.Code != "" || (chunk.Retryable != nil && !*chunk.Retryable) {
			writer.err = &StreamError{
				Message:      chunk.Error,
				Code:         chunk.Code,
				NonRetryable: chunk.Retryable != nil && !*chunk.Retryable,
			}
		} else {
			writer.err = errors.New(chunk.Error)
		}
	default:
		writer.text.WriteString(chunk.Delta)
	}
	return nil
}

func (s *Service) CompleteStreamText(ctx context.Context, req ChatReq) (string, error) {
	writer := &streamTextWriter{}
	streamErr := s.Stream(ctx, req, writer, nil)
	var typed *StreamError
	if errors.As(writer.err, &typed) && typed.NonRetryable {
		return "", writer.err
	}
	if streamErr != nil {
		return "", streamErr
	}
	if writer.err != nil {
		return "", writer.err
	}
	text := writer.text.String()
	if strings.TrimSpace(text) == "" {
		return "", errors.New("llm stream empty response")
	}
	return text, nil
}

// Usage token 统计(透传到上层埋点)。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Stream 启动 SSE 流。
//
// onUsage 可为 nil;非 nil 时在收到 usage chunk 时回调一次。
func (s *Service) Stream(ctx context.Context, req ChatReq, w StreamWriter, onUsage func(Usage)) error {
	lease, err := s.tenantQueue.Acquire(ctx, req.TenantID)
	if err != nil {
		return err
	}
	defer lease.Release()
	ctx = lease.Context(ctx)
	if s.central != nil {
		// 节点模式:把中心 SSE 的每个 data payload 灌给上层 writer;节点侧自带心跳,
		// 防止中心思考期间 node→用户 连接被中间层 60s 断开。
		ctx, cancel := context.WithTimeout(ctx, StreamMaxDuration)
		var writeMu sync.Mutex
		var writeErr error
		safeWrite := func(str string) {
			writeMu.Lock()
			defer writeMu.Unlock()
			if writeErr != nil {
				return // 客户端已断/写失败:停止继续写,避免空转
			}
			if e := w.WriteChunk(str); e != nil {
				writeErr = e
				return
			}
			w.Flush()
		}
		hbDone := make(chan struct{})
		go func() {
			t := time.NewTicker(HeartbeatInterval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					close(hbDone)
					return
				case <-w.Done():
					close(hbDone)
					return
				case <-t.C:
					safeWrite(`: ping`)
				}
			}
		}()
		var written int
		handlePayload := func(payload string) {
			// The center emits usage as a dedicated control payload. Consume it
			// here instead of forwarding it to the article chunk writer, so node
			// realtime generation persists the same token totals as center mode.
			var control struct {
				Usage *Usage `json:"usage"`
				Delta string `json:"delta"`
			}
			if json.Unmarshal([]byte(payload), &control) == nil && control.Usage != nil {
				if onUsage != nil {
					onUsage(*control.Usage)
				}
				return
			}
			safeWrite(payload)
			written += len(control.Delta)
		}
		err := s.central.StreamRaw(ctx, CentralChatReq{
			Messages: req.Messages, Temperature: req.Temperature, MaxTokens: req.MaxTokens, Model: req.Model,
			ProviderID: s.effectivePreferredProvider(req), Multimodal: req.Multimodal,
			BillAction: req.BillAction, BillRefID: req.BillRefID,
			EncTemplate: req.EncTemplate, TemplateVars: req.TemplateVars,
		}, handlePayload)
		cancel()
		<-hbDone
		if payload := partialStreamFinish(written, err); payload != "" {
			safeWrite(payload)
		}
		if writeErr != nil {
			return writeErr // 把写失败上抛,handler 可感知断流
		}
		return err
	}
	provider, key, err := s.pickProvider(req)
	if err != nil {
		return err
	}
	newClient := s.newStreamClient
	if newClient == nil {
		newClient = func(baseURL, apiKey, model string) streamClient {
			return infrallm.New(baseURL, apiKey, model)
		}
	}
	client := newClient(provider.BaseURL, key, firstNonEmpty(req.Model, provider.Model))

	ctx, cancel := context.WithTimeout(ctx, StreamMaxDuration)

	// 心跳:独立 goroutine 周期发 ": ping" SSE 注释行
	hbDone := make(chan struct{})
	var writeMu sync.Mutex
	safeWrite := func(s string) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return w.WriteChunk(s)
	}
	go func() {
		t := time.NewTicker(HeartbeatInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				close(hbDone)
				return
			case <-w.Done():
				close(hbDone)
				return
			case <-t.C:
				_ = safeWrite(`: ping`)
				w.Flush()
			}
		}
	}()
	// 合并 defer:LLM 流正常结束时,先 cancel() 触发 ctx.Done(),
	// 心跳 goroutine 才会跳出 select 并 close(hbDone),然后主流程才能 return。
	//
	// 之前两个独立 defer(cancel + <-hbDone)在 LIFO 顺序下变成"先等 hbDone 再 cancel",
	// 而 hbDone 只在 ctx.Done 时关闭 → 死等 ctx 超时(StreamMaxDuration),
	// 导致 SSE 上层 handler 拿不到 Stream return,前端看到"文章已经输出完但仍在流式中"。
	defer func() {
		cancel()
		<-hbDone
	}()

	var written int
	err = client.ChatStream(ctx, infrallm.ChatRequest{
		Model:       firstNonEmpty(req.Model, provider.Model),
		Messages:    req.Messages,
		Temperature: req.Temperature,
		MaxTokens:   resolveMaxTokens(req.MaxTokens, provider.MaxTokens),
	}, func(c infrallm.StreamChunk) {
		if c.Err != nil {
			return
		}
		if c.Usage != nil && onUsage != nil {
			onUsage(Usage{
				PromptTokens:     c.Usage.PromptTokens,
				CompletionTokens: c.Usage.CompletionTokens,
				TotalTokens:      c.Usage.TotalTokens,
			})
		}
		if c.Delta != "" {
			payload := fmt.Sprintf(`{"delta":%q}`, c.Delta)
			if err := safeWrite(payload); err == nil {
				written += len(c.Delta)
				w.Flush()
			}
		}
		if c.FinishReason != "" {
			_ = safeWrite(fmt.Sprintf(`{"finish":%q}`, c.FinishReason))
			w.Flush()
		}
	})

	if payload := partialStreamFinish(written, err); payload != "" {
		_ = safeWrite(payload)
		w.Flush()
		return nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	_ = safeWrite(`[DONE]`)
	w.Flush()
	return nil
}

func partialStreamFinish(written int, err error) string {
	if written == 0 || err == nil || errors.Is(err, io.EOF) {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return `{"finish":"timeout","partial":true}`
	}
	return `{"finish":"interrupted","partial":true}`
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}
