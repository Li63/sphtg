package wechatmp

import (
	"encoding/json"
	"regexp"
	"strings"
)

// template_render.go · 推送模板字段渲染(可自定义 + 给足默认)。
//
// 每类事件定义:① 可用变量 Vars(发送时由各 Notify* 填实际值);② 默认字段映射 DefaultFields
// (模板字段 → 含 {var} 占位的内容模板)。配置方可在「推送规则」里存 field_map 覆盖默认、适配任意
// 已申请模板的字段名(first/keyword1/... 或 thing1/time2/...)。
//
// 渲染顺序:field_map 为空 → 用 DefaultFields(行为同重构前写死);否则用 field_map。再把内容模板里的
// {var} 替换成本次事件的实际值。前端字段编辑器与后端默认渲染共用本文件的 EventMeta,单一事实源。

// EventVar 一个可用变量(前端变量标签 + 说明)。
type EventVar struct {
	Key  string `json:"key"`
	Desc string `json:"desc"`
}

// EventMeta 一个事件的渲染元信息。
type EventMeta struct {
	EventType     string            `json:"event_type"`
	Vars          []EventVar        `json:"vars"`
	DefaultFields map[string]string `json:"default_fields"`
}

// eventMetas 8 类事件的可用变量 + 默认字段。DefaultFields 一字不差对齐重构前 push.go 写死的内容。
var eventMetas = map[string]EventMeta{
	EventArticleGenerated: {
		EventType: EventArticleGenerated,
		Vars:      []EventVar{{Key: "kind", Desc: "文章类型"}, {Key: "title", Desc: "文章标题"}, {Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "您的文章已生成", "keyword1": "{kind}", "keyword2": "{title}",
			"keyword3": "{time}", "remark": "点击查看文章详情。",
		},
	},
	EventSelfmediaResult: {
		EventType: EventSelfmediaResult,
		Vars: []EventVar{{Key: "platform", Desc: "平台"}, {Key: "title", Desc: "文章标题"},
			{Key: "result", Desc: "发布结果(成功/失败)"}, {Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "自媒体发文结果", "keyword1": "{platform}", "keyword2": "{title}",
			"keyword3": "{result}", "remark": "点击查看各平台发布明细。",
		},
	},
	EventMediaSquareStatus: {
		EventType: EventMediaSquareStatus,
		Vars: []EventVar{{Key: "platform", Desc: "平台"}, {Key: "title", Desc: "文章标题"},
			{Key: "statusText", Desc: "投放状态"}, {Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "媒体投放状态更新", "keyword1": "{platform}", "keyword2": "{title}",
			"keyword3": "{statusText}", "remark": "点击查看媒体投放明细。",
		},
	},
	EventPublishBatchDone: {
		EventType: EventPublishBatchDone,
		Vars: []EventVar{{Key: "total", Desc: "总篇数"}, {Key: "success", Desc: "成功篇数"},
			{Key: "failed", Desc: "失败篇数"}, {Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "批量发布任务已完成", "keyword1": "批量发布 · 共 {total} 篇",
			"keyword2": "成功 {success} 篇 / 失败 {failed} 篇", "keyword3": "{time}", "remark": "点击查看发布明细。",
		},
	},
	EventAutomationDone: {
		EventType: EventAutomationDone,
		Vars: []EventVar{{Key: "taskName", Desc: "任务名"}, {Key: "articleTitle", Desc: "文章标题"},
			{Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "自动任务已执行", "keyword1": "{taskName}", "keyword2": "{articleTitle}",
			"keyword3": "{time}", "remark": "已生成文章并提交发布渠道,点击查看。",
		},
	},
	EventMetricReport: {
		EventType: EventMetricReport,
		Vars: []EventVar{{Key: "brandName", Desc: "品牌名"}, {Key: "taskName", Desc: "任务名"},
			{Key: "score", Desc: "综合评分"}, {Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "您的 AI 可见度分析报告已生成", "keyword1": "AI 测评报告", "keyword2": "{taskName}",
			"keyword3": "综合评分 {score} 分", "remark": "点击查看完整报告与优化建议。",
		},
	},
	EventMetricAlarm: {
		EventType: EventMetricAlarm,
		Vars: []EventVar{{Key: "brandName", Desc: "品牌名"}, {Key: "taskName", Desc: "任务名"},
			{Key: "score", Desc: "综合评分"}, {Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "数据看板评分告警", "keyword1": "{brandName}", "keyword2": "{taskName}",
			"keyword3": "综合评分 {score} 分,低于预警线", "remark": "点击查看报告,及时优化 AI 可见度。",
		},
	},
	EventSchoolNew: {
		EventType: EventSchoolNew,
		Vars: []EventVar{{Key: "title", Desc: "内容标题"}, {Key: "category", Desc: "栏目"},
			{Key: "time", Desc: "时间"}},
		DefaultFields: map[string]string{
			"first": "运营学堂上新,点击查看", "keyword1": "{title}", "keyword2": "{category}",
			"keyword3": "{time}", "remark": "点击阅读全文。",
		},
	},
}

// EventMetaAll 按 AllEventTypes() 的稳定顺序返回全部事件元信息(前端渲染字段编辑器/变量标签用)。
func EventMetaAll() []EventMeta {
	out := make([]EventMeta, 0, len(eventMetas))
	for _, et := range AllEventTypes() {
		if m, ok := eventMetas[et]; ok {
			out = append(out, m)
		}
	}
	return out
}

// defaultFieldsFor 返回某事件的默认字段映射【副本】(无则空 map,绝不返回 nil 给调用方污染)。
func defaultFieldsFor(eventType string) map[string]string {
	m := map[string]string{}
	if meta, ok := eventMetas[eventType]; ok {
		for k, v := range meta.DefaultFields {
			m[k] = v
		}
	}
	return m
}

// renderData 据规则的 field_map(空则内置默认)+ 本次事件变量,渲染成微信模板消息 data。
func (s *Service) renderData(rule *PushRule, eventType string, vars map[string]string) map[string]templateData {
	fields := defaultFieldsFor(eventType)
	if rule != nil && strings.TrimSpace(rule.FieldMap) != "" {
		var custom map[string]string
		if err := json.Unmarshal([]byte(rule.FieldMap), &custom); err == nil && len(custom) > 0 {
			fields = custom
		}
	}
	out := make(map[string]templateData, len(fields))
	for k, tpl := range fields {
		out[k] = td(substituteVars(tpl, vars))
	}
	return out
}

// varPlaceholderRe 匹配 {key} 占位(key 为 \w+)。
var varPlaceholderRe = regexp.MustCompile(`\{(\w+)\}`)

// substituteVars 把内容模板里的 {key} 占位替换成实际值;未知占位原样保留。
// 单遍扫描(非逐变量 ReplaceAll):替换进来的【值】不再参与后续匹配,杜绝跨变量误替换
// (如标题字面量恰为 "{time}" 被二次替换)与 map 迭代顺序导致的非确定性输出。
func substituteVars(tpl string, vars map[string]string) string {
	if tpl == "" || !strings.Contains(tpl, "{") {
		return tpl
	}
	return varPlaceholderRe.ReplaceAllStringFunc(tpl, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

// validateFieldMap 校验 field_map(配置方提交)是合法的 {string:string} JSON;空串=用默认,合法。
func validateFieldMap(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "", err
	}
	// 重新 marshal 归一(去多余空白);空对象视作"用默认"。
	if len(m) == 0 {
		return "", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
