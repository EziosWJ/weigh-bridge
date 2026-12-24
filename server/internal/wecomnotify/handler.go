package wecomnotify

import (
	"errors"
	"io"
	"log/slog"
	"strconv"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/auth"
	platformhttp "github.com/EziosWJ/weighbridge/server/internal/platform/http"
	"github.com/EziosWJ/weighbridge/server/internal/rbac"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	service     *Service
	permissions *rbac.Service
}

func NewHandler(service *Service, permissions *rbac.Service) *Handler {
	return &Handler{service: service, permissions: permissions}
}

func RegisterRoutes(router gin.IRouter, h *Handler) {
	view := rbac.RequirePermission(h.permissions, "weighing:wecom:view")
	manage := rbac.RequirePermission(h.permissions, "weighing:wecom:manage")
	router.GET("/wecom-bot", view, h.view)
	router.PUT("/wecom-bot", manage, h.save)
	router.POST("/wecom-bot/test", manage, h.test)
	router.POST("/wecom-bot/reconnect", manage, h.reconnect)
	router.GET("/wecom-bot/preview", view, h.preview)
	router.POST("/wecom-bot/preview", view, h.previewBody)
	router.GET("/wecom-bot/summary-rules", view, h.summaryRules)
	router.POST("/wecom-bot/summary-rules", manage, h.saveSummaryRule)
	router.DELETE("/wecom-bot/summary-rules/:id", manage, h.deleteSummaryRule)
}

func (h *Handler) summaryRules(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	value, err := h.service.ListSummaryRules(c.Request.Context())
	writeResult(c, value, err)
}

func (h *Handler) saveSummaryRule(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	var input SummaryRuleInput
	if c.ShouldBindJSON(&input) != nil {
		writeResult(c, nil, ErrInvalid)
		return
	}
	value, err := h.service.SaveSummaryRule(c.Request.Context(), input, requestEvent(c))
	writeResult(c, value, err)
}

func (h *Handler) deleteSummaryRule(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		writeResult(c, nil, ErrInvalid)
		return
	}
	version, err := strconv.ParseInt(c.Query("version"), 10, 64)
	if err != nil {
		writeResult(c, nil, ErrInvalid)
		return
	}
	if err := h.service.DeleteSummaryRule(c.Request.Context(), id, version, requestEvent(c)); err != nil {
		writeResult(c, nil, err)
		return
	}
	writeResult(c, gin.H{}, nil)
}

func (h *Handler) view(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	value, err := h.service.View(c.Request.Context())
	writeResult(c, value, err)
}

func (h *Handler) save(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	var input BotConfigInput
	if c.ShouldBindJSON(&input) != nil {
		writeResult(c, nil, ErrInvalid)
		return
	}
	value, err := h.service.SaveConfig(c.Request.Context(), input, requestEvent(c))
	writeResult(c, value, err)
}

func (h *Handler) test(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	var input TestInput
	if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
		writeResult(c, nil, ErrInvalid)
		return
	}
	value, err := h.service.SendTest(c.Request.Context(), input, requestEvent(c))
	if err != nil && !isBusinessError(err) {
		slog.Default().Warn("企业微信机器人测试发送失败", "err", err)
		platformhttp.WriteError(c, 200, 400, "测试发送失败："+err.Error(), nil)
		return
	}
	writeResult(c, value, err)
}

func (h *Handler) preview(c *gin.Context) {
	h.previewWithInput(c, PreviewInput{
		Stage:              c.Query("stage"),
		Format:             c.Query("format"),
		TextTemplate:       c.Query("textTemplate"),
		TextCustomTemplate: c.Query("textCustomTemplate"),
	})
}

func (h *Handler) previewBody(c *gin.Context) {
	var input PreviewInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeResult(c, nil, ErrInvalid)
		return
	}
	h.previewWithInput(c, input)
}

func (h *Handler) previewWithInput(c *gin.Context, input PreviewInput) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	value, err := h.service.Preview(c.Request.Context(), input)
	if err != nil && !isBusinessError(err) {
		slog.Default().Warn("企业微信机器人效果预览生成失败", "err", err)
		platformhttp.WriteError(c, 500, 500, "效果预览生成失败", nil)
		return
	}
	writeResult(c, value, err)
}

func (h *Handler) reconnect(c *gin.Context) {
	if h.service == nil {
		writeResult(c, nil, ErrUnavailable)
		return
	}
	value, err := h.service.Reconnect(c.Request.Context(), requestEvent(c))
	writeResult(c, value, err)
}

func isBusinessError(err error) bool {
	return errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrKeyMissing) || errors.Is(err, ErrNotReady) || errors.Is(err, ErrUnavailable)
}

func writeResult(c *gin.Context, value any, err error) {
	if err == nil {
		platformhttp.OK(c, value)
		return
	}
	switch {
	case errors.Is(err, ErrForbidden):
		platformhttp.WriteError(c, 403, 403, err.Error(), nil)
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrConflict), errors.Is(err, ErrKeyMissing), errors.Is(err, ErrNotReady):
		platformhttp.WriteError(c, 200, 400, err.Error(), nil)
	case errors.Is(err, ErrUnavailable):
		platformhttp.WriteError(c, 503, 503, err.Error(), nil)
	default:
		slog.Default().Error("企业微信机器人请求失败", "err", err)
		platformhttp.WriteError(c, 500, 500, "企业微信机器人处理失败", nil)
	}
}

func requestEvent(c *gin.Context) audit.Event {
	principal, _ := auth.PrincipalFromContext(c.Request.Context())
	m, _ := platformhttp.RequestMetaFromContext(c.Request.Context())
	return audit.Event{Metadata: audit.Metadata{
		ActorID: principal.UserID, RequestID: m.RequestID, ClientIP: m.ClientIP,
		UserAgent: m.UserAgent, RequestMethod: c.Request.Method, RequestURL: c.Request.URL.RequestURI(),
	}}
}
