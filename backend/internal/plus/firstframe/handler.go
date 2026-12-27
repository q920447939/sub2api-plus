package firstframe

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/plus/plusconfig"
	"github.com/gin-gonic/gin"
)

// Handler 管理端 HTTP 接口。
type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterAdminRoutes 挂载到 /api/v1/plus/admin 组。
func (h *Handler) RegisterAdminRoutes(g *gin.RouterGroup) {
	ff := g.Group("/first-frame")
	ff.GET("/settings", h.getSettings)
	ff.PUT("/settings", h.putSettings)
	ff.GET("/groups", h.getGroups)
	ff.PUT("/groups/batch", h.putGroupsBatch)
	ff.PUT("/groups/:id", h.putGroup)
	ff.GET("/accounts", h.getAccounts)
	ff.PUT("/accounts/batch", h.putAccountsBatch)
	ff.PUT("/accounts/:id", h.putAccount)
}

// getSettings GET /plus/admin/first-frame/settings
// 返回全局开关配置与适用平台列表及各平台统计摘要。
func (h *Handler) getSettings(c *gin.Context) {
	overview, err := h.svc.Overview(c.Request.Context())
	if err != nil {
		h.internal(c, err)
		return
	}
	response.Success(c, overview)
}

// getGroups GET /plus/admin/first-frame/groups?platform=openai&status=&override=&search=&page=1&page_size=20
func (h *Handler) getGroups(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	view, err := h.svc.ListGroups(c.Request.Context(), GroupQuery{
		Platform: c.Query("platform"),
		Status:   c.Query("status"),
		Override: c.Query("override"),
		Search:   c.Query("search"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, view)
}

// getAccounts GET /plus/admin/first-frame/accounts?platform=openai&group_id=59&status=&override=&search=&page=1&page_size=20
func (h *Handler) getAccounts(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	groupFilter := c.Query("group_id")
	if groupFilter == "" {
		groupFilter = c.Query("group")
	}
	view, err := h.svc.ListAccounts(c.Request.Context(), AccountQuery{
		Platform: c.Query("platform"),
		Group:    groupFilter,
		Status:   c.Query("status"),
		Override: c.Query("override"),
		Search:   c.Query("search"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, view)
}

// SaveGlobalRequest 全局配置保存请求。
type SaveGlobalRequest struct {
	Enabled           bool                       `json:"enabled"`
	Groups            map[string]bool            `json:"groups"`
	GroupAccounts     map[string]map[string]bool `json:"group_accounts"`
	UngroupedAccounts map[string]bool            `json:"ungrouped_accounts"`
	Version           int64                      `json:"version"`
}

// putSettings PUT /plus/admin/first-frame/settings
func (h *Handler) putSettings(c *gin.Context) {
	var req SaveGlobalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	ver, err := h.svc.SaveGlobal(c.Request.Context(), req)
	if err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, gin.H{"version": ver})
}

type overrideReq struct {
	GroupID string `json:"group_id"`
	Value   *bool  `json:"value"`
}

type batchOverrideReq struct {
	GroupID string  `json:"group_id"`
	IDs     []int64 `json:"ids"`
	Value   *bool   `json:"value"`
}

// putGroup PUT /plus/admin/first-frame/groups/:id  body: {"value": true|false}
func (h *Handler) putGroup(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid group id")
		return
	}
	var req overrideReq
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	if err := h.svc.SetGroupOverride(c.Request.Context(), id, req.Value); err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, gin.H{"id": id, "value": req.Value})
}

// putGroupsBatch PUT /plus/admin/first-frame/groups/batch  body: {"ids": [1,2], "value": true|false}
func (h *Handler) putGroupsBatch(c *gin.Context) {
	var req batchOverrideReq
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	if err := h.svc.SetGroupsOverrideBatch(c.Request.Context(), req.IDs, req.Value); err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, gin.H{"updated": len(req.IDs), "value": req.Value})
}

// putAccount PUT /plus/admin/first-frame/accounts/:id  body: {"group_id": "59"|"ungrouped", "value": true|false}
func (h *Handler) putAccount(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid account id")
		return
	}
	var req overrideReq
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	scopeGroup := strings.TrimSpace(req.GroupID)
	if scopeGroup == "" {
		scopeGroup = strings.TrimSpace(c.Query("group_id"))
	}
	if err := h.svc.SetAccountOverride(c.Request.Context(), scopeGroup, id, req.Value); err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, gin.H{"id": id, "group_id": scopeGroup, "value": req.Value})
}

// putAccountsBatch PUT /plus/admin/first-frame/accounts/batch  body: {"group_id": "59"|"ungrouped", "ids": [1,2], "value": true|false}
func (h *Handler) putAccountsBatch(c *gin.Context) {
	var req batchOverrideReq
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid request body")
		return
	}
	scopeGroup := strings.TrimSpace(req.GroupID)
	if scopeGroup == "" {
		scopeGroup = strings.TrimSpace(c.Query("group_id"))
	}
	if err := h.svc.SetAccountsOverrideBatch(c.Request.Context(), scopeGroup, req.IDs, req.Value); err != nil {
		h.saveError(c, err)
		return
	}
	response.Success(c, gin.H{"updated": len(req.IDs), "group_id": scopeGroup, "value": req.Value})
}

func (h *Handler) saveError(c *gin.Context, err error) {
	if errors.Is(err, plusconfig.ErrVersionMismatch) {
		response.Error(c, http.StatusConflict, "配置已被他人修改，请刷新后重试")
		return
	}
	if errors.Is(err, errInvalidGroupKey) ||
		errors.Is(err, errInvalidAccountKey) ||
		errors.Is(err, errInvalidGroupID) ||
		errors.Is(err, errInvalidAccountID) ||
		errors.Is(err, errGroupScopeRequired) ||
		errors.Is(err, errAccountNotInGroup) ||
		errors.Is(err, errAccountHasGroups) ||
		errors.Is(err, errPlatformRequired) ||
		errors.Is(err, errInvalidPlatform) ||
		errors.Is(err, errPlatformNotApplicable) {
		response.BadRequest(c, err.Error())
		return
	}
	if errors.Is(err, errGroupNotFound) || errors.Is(err, errAccountNotFound) {
		response.Error(c, http.StatusNotFound, err.Error())
		return
	}
	h.internal(c, err)
}

func (h *Handler) internal(c *gin.Context, err error) {
	_ = c.Error(err)
	response.Error(c, http.StatusInternalServerError, "内部错误")
}
