package middleware

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const autoModelCandidateKey = "auto_model_candidate"

// AutoModelRouting consumes the allowlist's original model check so ordinary
// requests never reread their body or query the routing service.
func AutoModelRouting(routing *service.AutoModelRouting) gin.HandlerFunc {
	return func(c *gin.Context) {
		if routing == nil || c.Request.Method != http.MethodPost || !c.GetBool(autoModelCandidateKey) {
			c.Next()
			return
		}
		request := service.AutoRouteRequest{Capability: service.OpenAIEndpointCapabilityChatCompletions}
		switch c.FullPath() {
		case "/v1/chat/completions", "/chat/completions", "/v1/messages", "/messages",
			"/v1/messages/count_tokens", "/messages/count_tokens":
		case "/v1/responses", "/responses", "/backend-api/codex/responses":
		case "/v1/responses/*subpath", "/responses/*subpath", "/backend-api/codex/responses/*subpath":
			if c.Param("subpath") != "/compact" {
				c.Next()
				return
			}
			request.Compact = true
		default:
			groupModelAllowlistErrorWriter(c)(c, http.StatusBadRequest, "Model auto is only available on text generation endpoints")
			c.Abort()
			return
		}

		body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
		model := gjson.GetBytes(body, "model")
		models := requestmodel.FromBodyCandidates(c.FullPath(), c.GetHeader("Content-Type"), body)
		if err != nil || !gjson.ValidBytes(body) || model.Type != gjson.String ||
			!service.IsAutoModel(model.String()) || len(models) != 1 {
			groupModelAllowlistErrorWriter(c)(c, http.StatusBadRequest, "Provide exactly one JSON model field for auto routing")
			c.Abort()
			return
		}
		key, _ := GetAPIKeyFromContext(c)
		request.UserRole, _ = GetUserRoleFromContext(c)
		request.Session = service.AutoRouteSession(c.Request.Header, body)
		decision, err := routing.Resolve(c.Request.Context(), key.UserID, key.Group, request)
		c.Header("X-Sub2API-Auto-Route-Reason", decision.Reason)
		if err != nil || decision.Model == "" {
			groupModelAllowlistErrorWriter(c)(c, http.StatusServiceUnavailable, "No eligible text model is currently available for auto routing")
			c.Abort()
			return
		}
		rewritten, err := sjson.SetBytes(body, "model", decision.Model)
		if err != nil {
			groupModelAllowlistErrorWriter(c)(c, http.StatusBadRequest, "Could not rewrite the auto model")
			c.Abort()
			return
		}
		requestmodel.ResetRequestBody(c.Request, rewritten)
		ctx := service.WithAutoRequestedModel(c.Request.Context())
		if decision.SkipAstra {
			ctx = service.WithAstraQuotaExhausted(ctx)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Header("X-Sub2API-Auto-Routed-Model", decision.Model)
		c.Next()
	}
}
