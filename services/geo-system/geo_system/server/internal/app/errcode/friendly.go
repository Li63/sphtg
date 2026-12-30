// Package errcode 把后端底层错误(尤其 MySQL 驱动原始报错)翻译成
// 用户能看懂的中文提示 + 结构化 code,避免「Error 1406 (22001): Data too long…」
// 这类技术细节直接弹到用户面前。
//
// 用法(handler 里):
//
//	if err := h.Svc.Create(...); err != nil {
//	    errcode.JSON(c, http.StatusBadRequest, err)
//	    return
//	}
//
// JSON 会输出 {"error": "<友好文案>", "code": "<码>"}(无可识别码时 code 省略,
// error 退回原始错误文案——业务层 errors.New 本就是中文友好文案)。
// 前端 client.ts 的 FRIENDLY_BY_CODE 可按 code 再兜一层(双保险)。
package errcode

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// Translate 把底层错误翻译成 (code, friendlyMsg)。
//   - 能识别的 DB 约束错误:返回稳定 code + 中文提示。
//   - 不认识的错误:code="" + 原始错误文案(业务错误通常已是中文)。
func Translate(err error) (code string, msg string) {
	if err == nil {
		return "", ""
	}
	raw := err.Error()
	low := strings.ToLower(raw)

	// MySQL 1406:Data too long for column 'xxx' —— 输入超出列长上限。
	// 只按带引号的列名(schema 列名,非用户数据)判断,避免被 VALUE 里的子串误判。
	if strings.Contains(raw, "1406") || strings.Contains(low, "data too long") {
		switch {
		case strings.Contains(low, "'description'"):
			return "data_too_long_description", "描述内容过长,请精简后再保存"
		case strings.Contains(low, "'name'"):
			return "data_too_long_name", "名称过长,请缩短后再保存"
		case strings.Contains(low, "'title'"):
			return "data_too_long_title", "标题过长,请缩短后再保存"
		case strings.Contains(low, "'summary'"):
			return "data_too_long_summary", "摘要过长,请缩短后再保存"
		default:
			return "data_too_long", "输入内容过长,请检查是否有超长文本后重试"
		}
	}

	// MySQL 1062:Duplicate entry 'VALUE' for key 'KEYNAME' —— 唯一约束冲突。
	// 只在「for key '<键名>'」段里判 name,避免被用户输入的 VALUE(可能含 name 子串)误导。
	if strings.Contains(raw, "1062") || strings.Contains(low, "duplicate entry") {
		keyPart := low
		if i := strings.Index(low, "for key"); i >= 0 {
			keyPart = low[i:]
		}
		if strings.Contains(keyPart, "name") {
			return "name_duplicate", "已存在同名记录,请换一个名称"
		}
		return "duplicate_entry", "该数据已存在,请勿重复提交"
	}

	// MySQL 1265:Data truncated for column —— 枚举/类型不匹配被截断。
	if strings.Contains(raw, "1265") || strings.Contains(low, "data truncated") {
		return "data_truncated", "提交的内容格式不正确,请检查后重试"
	}

	// 不认识:原样返回(业务层错误一般已是中文友好文案)。
	return "", raw
}

// JSON 用 Translate 的结果向客户端回错误响应。
func JSON(c *gin.Context, status int, err error) {
	code, msg := Translate(err)
	body := gin.H{"error": msg}
	if code != "" {
		body["code"] = code
	}
	c.JSON(status, body)
}
