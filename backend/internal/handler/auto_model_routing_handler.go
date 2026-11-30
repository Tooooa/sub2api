package handler

import (
	"context"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type AutoModelRoutingHandler struct {
	routing *service.AutoModelRouting
	groups  *service.APIKeyService
}

func NewAutoModelRoutingHandler(routing *service.AutoModelRouting, groups *service.APIKeyService) *AutoModelRoutingHandler {
	return &AutoModelRoutingHandler{routing: routing, groups: groups}
}

func (h *AutoModelRoutingHandler) Get(c *gin.Context) { h.modelRouting(c, false) }
func (h *AutoModelRoutingHandler) Put(c *gin.Context) { h.modelRouting(c, true) }

func (h *AutoModelRoutingHandler) modelRouting(c *gin.Context, update bool) {
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Authentication required")
		return
	}
	groupID, err := strconv.ParseInt(c.DefaultQuery("group_id", "4"), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "group_id must be a positive integer")
		return
	}
	var input struct {
		service.AutoRouteConfig
		GroupID *int64 `json:"group_id"`
	}
	if update {
		if c.ShouldBindJSON(&input) != nil || (input.GroupID != nil && *input.GroupID <= 0) {
			response.BadRequest(c, "Invalid auto routing configuration")
			return
		}
		if input.GroupID != nil {
			groupID = *input.GroupID
		}
	}

	ctx := c.Request.Context()
	group, err := h.availableRoutingGroup(ctx, subject.UserID, groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if group == nil || !service.AutoRoutingEnabled(group) {
		response.NotFound(c, "Auto routing is not enabled for this group")
		return
	}
	cfg, err := h.routing.Config(ctx, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if update {
		if err := input.AutoRouteConfig.Validate(group, cfg); err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		cfg, err = h.routing.Save(ctx, subject.UserID, input.AutoRouteConfig)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	role, _ := middleware.GetUserRoleFromContext(c)
	quota, quotaErr := h.routing.AstraQuota().Status(ctx, subject.UserID, role)
	if quotaErr != nil {
		response.ErrorFrom(c, quotaErr)
		return
	}
	preview, err := h.routing.Preview(ctx, subject.UserID, group, cfg, quota)
	if err != nil {
		// An unavailable scheduler must never make a committed save look failed.
		preview.Reason = "preview_unavailable"
	}
	glm, gpt := service.AutoRouteModels(group)
	response.Success(c, struct {
		AstraQuota service.AstraQuotaStatus `json:"astra_quota"`
		Config     service.AutoRouteConfig  `json:"config"`
		GLMModels  []string                 `json:"glm_models"`
		GPTModels  []string                 `json:"gpt_models"`
		GroupID    int64                    `json:"group_id"`
		service.AutoRouteDecision
	}{AstraQuota: quota, Config: cfg, GLMModels: glm, GPTModels: gpt, GroupID: group.ID, AutoRouteDecision: preview})
}

func (h *AutoModelRoutingHandler) availableRoutingGroup(ctx context.Context, userID, groupID int64) (*service.Group, error) {
	groups, err := h.groups.GetAvailableGroups(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		if groups[i].ID == groupID {
			return &groups[i], nil
		}
	}
	return nil, nil
}
