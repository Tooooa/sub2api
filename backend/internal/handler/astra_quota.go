package handler

import (
	"context"
	"net/http"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *OpenAIGatewayHandler) astraAdmission(ctx context.Context, apiKey *service.APIKey, model string) (int, string) {
	if h.autoModelRouting == nil || apiKey == nil || apiKey.User == nil ||
		apiKey.User.Role != service.RoleUser || !service.IsAstraModel(model) {
		return 0, ""
	}
	status, err := h.autoModelRouting.AstraQuota().Status(ctx, apiKey.UserID, apiKey.User.Role)
	if err != nil {
		return http.StatusServiceUnavailable, "暂时无法核对 Astra 周额度，请稍后重试或使用其他模型"
	}
	if status.Exhausted() {
		return http.StatusTooManyRequests, status.Message()
	}
	return 0, ""
}

func (h *OpenAIGatewayHandler) rejectAstraQuota(c *gin.Context, apiKey *service.APIKey, model string, anthropic, streamStarted bool) bool {
	status, message := h.astraAdmission(c.Request.Context(), apiKey, model)
	if status == 0 {
		return false
	}
	errType := "api_error"
	if status == http.StatusTooManyRequests {
		errType = "rate_limit_error"
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	}
	if anthropic {
		h.anthropicStreamingAwareError(c, status, errType, message, streamStarted)
	} else {
		h.handleStreamingAwareError(c, status, errType, message, streamStarted)
	}
	return true
}

func astraRequestRole(c *gin.Context) string {
	role, _ := middleware2.GetUserRoleFromContext(c)
	return role
}
