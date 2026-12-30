// handler.go 持有安装向导的 gin HTTP handlers。
package install

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Handler 持有 Service 引用。
type Handler struct {
	Svc *Service
}

// Register 把所有安装向导路由挂到 group(typically /api/v1/install)。
func Register(g *gin.RouterGroup, h *Handler) {
	g.GET("/status", h.status)
	g.POST("/db/test", h.testDB)
	g.POST("/redis/test", h.testRedis)
	g.POST("/run", h.run)
	g.POST("/convert/probe", h.convertProbe)
	g.POST("/convert/run", h.convertRun)
}

func (h *Handler) status(c *gin.Context) {
	c.JSON(http.StatusOK, h.Svc.Status())
}

func (h *Handler) testDB(c *gin.Context) {
	var req DBTestReq
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	resp, err := h.Svc.TestDB(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) testRedis(c *gin.Context) {
	var req RedisTestReq
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	resp, err := h.Svc.TestRedis(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) run(c *gin.Context) {
	if h.Svc.Installed() {
		c.JSON(http.StatusConflict, gin.H{"error": "already installed"})
		return
	}
	var req RunReq
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	resp, err := h.Svc.Run(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": err.Error(),
			"steps": resp.Steps, // 部分进度方便排查
		})
		return
	}
	// 先把 HTTP 响应写完，再异步触发自重启。
	c.JSON(http.StatusOK, resp)
	if resp.OK {
		h.Svc.TriggerComplete()
	}
}

// convertProbe 探测目标库是否可「升级为独立中心」(只读)。
func (h *Handler) convertProbe(c *gin.Context) {
	var req DBTestReq
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	resp, err := h.Svc.ProbeConvert(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// convertRun 执行「节点→独立中心」升级:跑迁移 + 数据订正 + 写中心形态 config/lock,成功后自重启。
func (h *Handler) convertRun(c *gin.Context) {
	if h.Svc.Installed() {
		c.JSON(http.StatusConflict, gin.H{"error": "already installed"})
		return
	}
	var req ConvertRunReq
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	resp, err := h.Svc.RunConvert(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": err.Error(),
			"steps": resp.Steps,
		})
		return
	}
	c.JSON(http.StatusOK, resp)
	if resp.OK {
		h.Svc.TriggerComplete()
	}
}

func badRequest(c *gin.Context, err error) {
	c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
}
