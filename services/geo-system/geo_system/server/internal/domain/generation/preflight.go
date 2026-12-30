package generation

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

const (
	// InputIssueMissingVariables is retained for response compatibility with
	// clients released before placeholder validation became non-blocking. The
	// current pipeline does not emit it: prompt bodies commonly contain output
	// examples and nested paths that are not request-time input variables.
	InputIssueMissingVariables = "missing_template_variables"
)

// InputIssue is a safe, user-facing description of a deterministic generation
// configuration problem. Prompt placeholders are not exposed as issues because
// arbitrary {{...}} blocks may describe output examples rather than inputs;
// unresolved placeholders are cleaned immediately before the model call.
type InputIssue struct {
	Code          string   `json:"code"`
	TemplateID    int64    `json:"template_id"`
	TemplateName  string   `json:"template_name"`
	MissingFields []string `json:"missing_fields,omitempty"`
	Message       string   `json:"message"`
}

// InputValidationError is returned before any model call when a generation
// request cannot satisfy its selected template.
type InputValidationError struct {
	Issues []InputIssue
}

func (e *InputValidationError) Error() string {
	if e == nil {
		return "生成配置校验未通过"
	}
	return FormatInputIssues(e.Issues)
}

// FormatInputIssues produces the concise message used by both API responses
// and non-HTTP generation callers.
func FormatInputIssues(issues []InputIssue) string {
	seen := make(map[string]struct{}, len(issues))
	parts := make([]string, 0, len(issues))
	for _, issue := range issues {
		message := strings.TrimSpace(issue.Message)
		if message == "" {
			continue
		}
		if _, ok := seen[message]; ok {
			continue
		}
		seen[message] = struct{}{}
		parts = append(parts, message)
	}
	if len(parts) == 0 {
		return "生成配置校验未通过"
	}
	return strings.Join(parts, "；")
}

type templateInputs struct {
	vars         map[string]string
	focusKeyword string
	wordRange    string
	ctaText      string
	ctaSection   string
}

// resolveTemplateInputs is the single source of truth for built-in prompt
// variables. Both preflight and the actual message builder use it.
func (s *Service) resolveTemplateInputs(req Req) templateInputs {
	vars := make(map[string]string, len(req.Variables)+12)
	for k, v := range req.Variables {
		vars[k] = v
	}

	wordRange := normalizeWordCountRange(req.WordCountRange)
	if _, ok := vars["word_count_range"]; !ok {
		vars["word_count_range"] = wordRange
	}
	focusKeyword := firstFocusKeyword(req.Keywords)
	fillBuiltinVar := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		if _, ok := vars[key]; !ok {
			vars[key] = value
		}
	}
	fillBuiltinVar("topic", firstNonEmpty(singleLineTitle(req.Title), focusKeyword))
	fillBuiltinVar("keywords", focusKeyword)
	fillBuiltinVar("keyword", focusKeyword)
	if s.orgInfo != nil {
		org := s.orgInfo(req.TenantID)
		fillBuiltinVar("company_name", org.Name)
		fillBuiltinVar("brand", org.Name)
		fillBuiltinVar("industry", org.Industry)
		fillBuiltinVar("category", org.Industry)
	}
	if tc := req.TargetCustomer; tc != nil {
		if strings.TrimSpace(tc.Category) != "" {
			vars["category"] = tc.Category
		}
		audience := tc.Category
		if len(tc.Industries) > 0 {
			audience = strings.Join(tc.Industries, "、")
		}
		fillBuiltinVar("target_audience", audience)
		fillBuiltinVar("audience", audience)
		fillBuiltinVar("region", strings.Join(tc.Regions, "、"))
	}
	fillBuiltinVar("year", strconv.Itoa(time.Now().Year()))

	ctaText := ""
	ctaSection := ""
	if req.ConversionGoalID > 0 && s.convGoals != nil {
		goal, err := s.convGoals.Get(req.TenantID, req.ConversionGoalID)
		if err != nil {
			s.log.Warn("generation.resolveTemplateInputs: conversion goal not found",
				zap.Int64("tenant_id", req.TenantID),
				zap.Int64("conversion_goal_id", req.ConversionGoalID),
				zap.Error(err))
		} else if goal != nil {
			ctaText = goal.Name
			ctaSection = "\n转化目标:" + goal.Name
			if goal.Description != "" {
				ctaSection += "(说明:" + goal.Description + ")"
			}
			if result := strings.TrimSpace(goal.ContactResult); result != "" && (req.IncludeContactInfo || !looksLikeContact(result)) {
				ctaSection += "\n联系结果(结尾 CTA 必须原样引用,不允许改写/造新号码/伪造链接):" + result
				if _, ok := vars["cta_contact"]; !ok {
					vars["cta_contact"] = result
				}
			}
			ctaSection += "\n"
			if _, ok := vars["cta"]; !ok {
				vars["cta"] = ctaText
			}
		}
	}

	return templateInputs{
		vars:         vars,
		focusKeyword: focusKeyword,
		wordRange:    wordRange,
		ctaText:      ctaText,
		ctaSection:   ctaSection,
	}
}

// ValidateInput performs read-only validation and never calls RAG or an LLM.
func (s *Service) ValidateInput(req Req) ([]InputIssue, error) {
	if s == nil || s.prompts == nil {
		return nil, errors.New("文章生成服务不可用")
	}
	if req.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	tpl, err := s.resolveTemplate(req)
	if err != nil {
		return nil, fmt.Errorf("template: %w", err)
	}
	if tpl.ContentEncrypted == 1 && (s.llm == nil || !s.llm.HasCentral()) {
		return nil, errors.New("encrypted template requires central proxy")
	}
	inputs := s.resolveTemplateInputs(req)
	return validateTemplateInputs(tpl, inputs.vars), nil
}

func validateTemplateInputs(tpl *prompt.Template, _ map[string]string) []InputIssue {
	if tpl == nil {
		return nil
	}
	return nil
}
