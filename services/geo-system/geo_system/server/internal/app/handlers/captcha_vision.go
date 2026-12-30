// handlers/captcha_vision.go 验证码「视觉识别」内部端点(geo-pybrowser → geo-server,回环)。
//
// 与 selfmedia.go 的 CaptchaSolve(geepass 坐标识别)并列,但走【多模态 LLM 看图】而非打码平台:
// Python 执行器撞到「按描述多选」的九宫格(字节 semantic_reasoning 等)时,把整块九宫格截图 + 描述
// POST 到此,由勾了「验证码识别」的多模态模型判定哪些格子匹配,返回格子序号。
// **只做识别不做执行**:点选/拖拽/过行为风控由 Python 侧负责。识别模型未配 → 503,Python 回落人工兜底。
package handlers

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// CaptchaVisionHandler 验证码视觉识别内部端点。PySup 提供回环鉴权 token;LLM 提供多模态识别。
// 两者任一为 nil = 功能未启用(端点返 503),Python 遇码回落人工兜底。
type CaptchaVisionHandler struct {
	PySup *pybrowser.Supervisor
	LLM   *llm.Service
}

// SolveGrid POST /internal/captcha/vision-solve
//
// 入参 {image_b64(九宫格整图,可带 data: 前缀)、description(自然语言描述)、cell_count(格子数,默认 9)}。
// 返回 {ok:true, result:{cells:[1-based 序号...]}};识别失败 {ok:false,error_code,error_detail}(Python 回落人工)。
// ⚠ 绝不回传 model key / 请求体;错误串仅含识别失败说明。
func (h *CaptchaVisionHandler) SolveGrid(c *gin.Context) {
	if h.PySup == nil || h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "验证码识别未启用"})
		return
	}
	const pfx = "Bearer "
	auth := c.GetHeader("Authorization")
	if !strings.HasPrefix(auth, pfx) ||
		subtle.ConstantTimeCompare([]byte(auth[len(pfx):]), []byte(h.PySup.Token())) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var req struct {
		ImageB64    string `json:"image_b64"`
		Description string `json:"description"`
		CellCount   int    `json:"cell_count"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	b64 := stripDataURL(req.ImageB64) // 复用 selfmedia.go 的 data: 前缀剥离
	if b64 == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "image_b64 必填"})
		return
	}
	// 组多模态可读的 data: URL 作为看图输入。
	dataURL := "data:image/png;base64," + b64
	cells, err := h.LLM.SolveGridCaptcha(c.Request.Context(), dataURL, req.Description, req.CellCount)
	if err != nil {
		// 识别失败(未配识别模型 / 模型报错 / 输出不可解析)→ Python 回落人工。绝不回传 key/请求体。
		c.JSON(http.StatusOK, gin.H{"ok": false, "error_code": "captcha_vision_failed", "error_detail": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "result": gin.H{"cells": cells}})
}
