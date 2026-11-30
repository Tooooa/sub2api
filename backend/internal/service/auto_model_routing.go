package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/redis/go-redis/v9"
	"github.com/tidwall/gjson"
)

const (
	AutoModel = "auto"

	autoPrimaryModel  = "glm-5.4"
	autoFallbackModel = "gpt-6.2-sol"
	autoMemoryTTL     = 100 * time.Millisecond
	autoRedisTTL      = 3 * time.Second
	autoSessionTTL    = 4 * time.Minute
	autoInvalidate    = "auto_route:invalidate"
)

var autoTextModelName = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,99}$")

type AutoRouteConfig struct {
	Mode          string `json:"mode"`
	PrimaryModel  string `json:"primary_model"`
	FallbackModel string `json:"fallback_model"`
	ManualModel   string `json:"manual_model"`
	UpdatedUnix   int64  `json:"updated_unix"`
}

type autoRouteVersion struct {
	Config   AutoRouteConfig
	Revision int64 // settings.updated_at distinguishes multiple saves within a second.
}

type autoRouteMemoryEntry struct {
	version autoRouteVersion
	expires time.Time
}

type AutoRouteDecision struct {
	SkipAstra bool   `json:"-"`
	Model     string `json:"preview_resolved_model"`
	Reason    string `json:"reason"`
}

type AutoRouteRequest struct {
	UserRole   string
	SkipAstra  bool
	Capability OpenAIEndpointCapability
	Compact    bool
	WebSocket  bool
	Session    string
}

type autoRouteAvailability struct {
	healthy bool
	free    bool
}

type autoRouteProbe func(context.Context, *Group, []string, AutoRouteRequest) (map[string]autoRouteAvailability, error)

// AutoModelRouting holds per-user preferences and selects a model before the
// normal gateway scheduler acquires account slots and performs billing.
type AutoModelRouting struct {
	quota    *AstraQuota
	settings SettingRepository
	redis    *redis.Client
	probe    autoRouteProbe

	mu         sync.Mutex
	memory     map[int64]autoRouteMemoryEntry
	generation uint64
	listening  atomic.Bool
}

func NewAutoModelRouting(settings SettingRepository, client *redis.Client, gateway *OpenAIGatewayService, quota *AstraQuota) *AutoModelRouting {
	return &AutoModelRouting{
		quota:    quota,
		settings: settings,
		redis:    client,
		probe:    gateway.autoRouteAvailability,
		memory:   make(map[int64]autoRouteMemoryEntry),
	}
}

func (s *AutoModelRouting) AstraQuota() *AstraQuota { return s.quota }

func DefaultAutoRouteConfig() AutoRouteConfig {
	return AutoRouteConfig{Mode: "smart", PrimaryModel: autoPrimaryModel, FallbackModel: autoFallbackModel, ManualModel: autoPrimaryModel}
}

func AutoRoutingEnabled(group *Group) bool {
	return group != nil && group.Platform == PlatformOpenAI && group.ModelAllowlist.Enabled && group.ModelAllowlist.Allows(AutoModel)
}

func IsAutoModel(model string) bool { return strings.EqualFold(strings.TrimSpace(model), AutoModel) }

func WithAutoRequestedModel(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxkey.RequestedPublicModel, AutoModel)
}

func AutoRouteSession(header http.Header, body []byte) string {
	for _, key := range []string{"session_id", "conversation_id", "X-Session-Id"} {
		if value := strings.TrimSpace(header.Get(key)); value != "" {
			return value
		}
	}
	for _, path := range []string{"prompt_cache_key", "metadata.user_id"} {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			return value
		}
	}
	return ""
}

func autoRouteFamily(model string) string {
	if !autoTextModelName.MatchString(model) || strings.Contains(model, "-image") {
		return ""
	}
	switch {
	case strings.HasPrefix(model, "glm-") && len(model) > len("glm-"):
		return "glm"
	case strings.HasPrefix(model, "codex-") && len(model) > len("codex-"):
		return "gpt"
	case strings.HasPrefix(model, "gpt-") && len(model) > len("gpt-") &&
		!strings.Contains(model, "-audio") && !strings.Contains(model, "-realtime") &&
		!strings.Contains(model, "-transcribe"):
		return "gpt"
	}
	return ""
}

func AutoRouteModels(group *Group) (glm, gpt []string) {
	glm, gpt = []string{}, []string{}
	if !AutoRoutingEnabled(group) {
		return glm, gpt
	}
	seen := make(map[string]bool, len(group.ModelAllowlist.Models))
	for _, entry := range group.ModelAllowlist.Models {
		model := strings.ToLower(strings.TrimSpace(entry))
		if seen[model] {
			continue
		}
		seen[model] = true
		switch autoRouteFamily(model) {
		case "glm":
			glm = append(glm, model)
		case "gpt":
			gpt = append(gpt, model)
		}
	}
	return glm, gpt
}

func (cfg *AutoRouteConfig) Validate(group *Group, current AutoRouteConfig) error {
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode != "smart" && cfg.Mode != "manual" {
		return errors.New("mode must be smart or manual")
	}
	fields := []struct {
		name    string
		model   *string
		current string
		family  string
	}{
		{"primary_model", &cfg.PrimaryModel, current.PrimaryModel, "glm"},
		{"fallback_model", &cfg.FallbackModel, current.FallbackModel, "gpt"},
		{"manual_model", &cfg.ManualModel, current.ManualModel, ""},
	}
	for _, field := range fields {
		*field.model = strings.ToLower(strings.TrimSpace(*field.model))
		family := autoRouteFamily(*field.model)
		if family == "" || (field.family != "" && family != field.family) {
			return fmt.Errorf("%s must name a supported text model", field.name)
		}
		selectedManual := field.name == "manual_model" && cfg.Mode == "manual" && current.Mode != "manual"
		if (*field.model != field.current || selectedManual) && !group.ModelAllowlist.Allows(*field.model) {
			return fmt.Errorf("%s is not available in this group", field.name)
		}
	}
	return nil
}

func autoSettingsKey(userID int64) string { return fmt.Sprintf("user_auto_route:%d", userID) }
func autoCacheKey(userID int64) string    { return fmt.Sprintf("auto_route:user:%d", userID) }

// StartInvalidation listens on both slots. The local cache has a short TTL and
// is bypassed until the subscription is established.
func (s *AutoModelRouting) StartInvalidation(ctx context.Context) {
	if s.redis == nil {
		return
	}
	sub := s.redis.Subscribe(ctx, autoInvalidate)
	go func() {
		defer func() { _ = sub.Close() }()
		for {
			event, err := sub.Receive(ctx)
			if err != nil {
				s.listening.Store(false)
				s.invalidate(0)
				if ctx.Err() != nil || errors.Is(err, redis.ErrClosed) {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(autoMemoryTTL):
					continue
				}
			}
			switch event := event.(type) {
			case *redis.Subscription:
				s.invalidate(0)
				s.listening.Store(true)
			case *redis.Message:
				userID, _ := strconv.ParseInt(event.Payload, 10, 64)
				s.invalidate(userID)
			}
		}
	}()
}

func (s *AutoModelRouting) invalidate(userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	if userID == 0 {
		clear(s.memory)
	} else {
		delete(s.memory, userID)
	}
}

func (s *AutoModelRouting) remember(userID int64, generation uint64, version autoRouteVersion) {
	if !s.listening.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != generation {
		return
	}
	if len(s.memory) >= 4096 {
		clear(s.memory)
	}
	s.memory[userID] = autoRouteMemoryEntry{version: version, expires: time.Now().Add(autoMemoryTTL)}
}

// A miss carries the value observed before reading PostgreSQL. A concurrent
// writer replaces that value with a unique marker so an in-flight stale read
// cannot refill the shared cache after the write.
var refillAutoRouteCache = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if (current or '') == ARGV[1] then
	return redis.call('PSETEX', KEYS[1], ARGV[3], ARGV[2])
end
return 0
`)

var invalidateAutoRouteCache = redis.NewScript(`
redis.call('PSETEX', KEYS[1], ARGV[1], ARGV[2])
return redis.call('PUBLISH', ARGV[3], ARGV[4])
`)

func (s *AutoModelRouting) load(ctx context.Context, userID int64) (autoRouteVersion, error) {
	s.mu.Lock()
	entry, generation := s.memory[userID], s.generation
	s.mu.Unlock()
	if s.listening.Load() && time.Now().Before(entry.expires) {
		return entry.version, nil
	}

	var raw string
	var cacheReadable bool
	key := autoCacheKey(userID)
	if s.redis != nil {
		value, err := s.redis.Get(ctx, key).Result()
		raw, cacheReadable = value, err == nil || errors.Is(err, redis.Nil)
		var version autoRouteVersion
		if err == nil && json.Unmarshal([]byte(raw), &version) == nil && version.Config.Mode != "" {
			s.remember(userID, generation, version)
			return version, nil
		}
	}
	version, err := s.loadPersisted(ctx, userID)
	if err != nil {
		return version, err
	}
	if s.redis != nil && cacheReadable {
		payload, marshalErr := json.Marshal(version)
		if marshalErr != nil {
			return version, marshalErr
		}
		if refillAutoRouteCache.Run(ctx, s.redis, []string{key}, raw, payload, autoRedisTTL.Milliseconds()).Val() == "OK" {
			s.remember(userID, generation, version)
		}
	}
	return version, nil
}

func (s *AutoModelRouting) loadPersisted(ctx context.Context, userID int64) (autoRouteVersion, error) {
	version := autoRouteVersion{Config: DefaultAutoRouteConfig()}
	row, err := s.settings.Get(ctx, autoSettingsKey(userID))
	if errors.Is(err, ErrSettingNotFound) {
		return version, nil
	}
	if err != nil {
		return version, err
	}
	version.Revision = row.UpdatedAt.UnixNano()
	return version, json.Unmarshal([]byte(row.Value), &version.Config)
}

func (s *AutoModelRouting) Config(ctx context.Context, userID int64) (AutoRouteConfig, error) {
	version, err := s.load(ctx, userID)
	return version.Config, err
}

func (s *AutoModelRouting) Save(ctx context.Context, userID int64, cfg AutoRouteConfig) (AutoRouteConfig, error) {
	cfg.UpdatedUnix = time.Now().Unix()
	payload, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.settings.Set(ctx, autoSettingsKey(userID), string(payload)); err != nil {
		return cfg, err
	}
	// Finish the invalidation even if the browser disconnects after commit.
	s.invalidate(userID)
	if s.redis != nil {
		invalidateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		marker := fmt.Sprintf("invalid:%d", time.Now().UnixNano())
		if err := invalidateAutoRouteCache.Run(invalidateCtx, s.redis, []string{autoCacheKey(userID)},
			autoRedisTTL.Milliseconds(), marker, autoInvalidate, userID).Err(); err != nil {
			slog.Warn("auto model routing cache invalidation failed", "user_id", userID, "error", err)
		}
	}
	return cfg, nil
}

func (s *AutoModelRouting) Resolve(ctx context.Context, userID int64, group *Group, request AutoRouteRequest) (AutoRouteDecision, error) {
	if !AutoRoutingEnabled(group) {
		return AutoRouteDecision{Reason: "not_enabled"}, nil
	}
	version, err := s.load(ctx, userID)
	if err != nil {
		return AutoRouteDecision{}, err
	}
	if s.quota != nil && request.UserRole == RoleUser {
		status, err := s.quota.Status(ctx, userID, request.UserRole)
		request.SkipAstra = err != nil || status.Exhausted()
	}
	return s.resolve(ctx, userID, group, request, version)
}

func (s *AutoModelRouting) Preview(ctx context.Context, userID int64, group *Group, cfg AutoRouteConfig, quota AstraQuotaStatus) (AutoRouteDecision, error) {
	return s.resolve(ctx, userID, group, AutoRouteRequest{Capability: OpenAIEndpointCapabilityChatCompletions, SkipAstra: quota.Exhausted()}, autoRouteVersion{Config: cfg})
}

func (s *AutoModelRouting) resolve(ctx context.Context, userID int64, group *Group, request AutoRouteRequest, version autoRouteVersion) (AutoRouteDecision, error) {
	cfg := version.Config
	candidates := autoRouteCandidates(group, cfg)
	if request.SkipAstra {
		if cfg.Mode == "manual" && IsAstraModel(cfg.ManualModel) && group.ModelAllowlist.Allows(autoFallbackModel) {
			candidates = append(candidates, autoFallbackModel)
		}
		candidates = slices.DeleteFunc(candidates, IsAstraModel)
	}
	if len(candidates) == 0 {
		return AutoRouteDecision{Reason: "unavailable"}, nil
	}
	availability, err := s.probe(ctx, group, candidates, request)
	if err != nil {
		return AutoRouteDecision{}, err
	}

	decision := chooseAutoRoute(group, cfg, candidates, availability)
	decision.SkipAstra = request.SkipAstra
	if request.SkipAstra && cfg.Mode == "manual" && IsAstraModel(cfg.ManualModel) {
		decision.Reason = "astra_quota_fallback"
	}
	if cfg.Mode != "smart" || request.Session == "" || s.redis == nil || decision.Model == "" {
		return decision, nil
	}
	key := fmt.Sprintf("auto_route:session:%d:%d:%d:%d:%x", userID, group.ID, cfg.UpdatedUnix,
		version.Revision, sha256.Sum256([]byte(request.Session)))
	if cached, err := s.redis.Get(ctx, key).Result(); err == nil {
		if availability[cached].healthy {
			_ = s.redis.Expire(ctx, key, autoSessionTTL).Err()
			return AutoRouteDecision{Model: cached, Reason: "session_sticky", SkipAstra: request.SkipAstra}, nil
		}
		_ = replaceAutoRouteSession.Run(ctx, s.redis, []string{key}, cached, decision.Model, autoSessionTTL.Milliseconds()).Err()
	} else if errors.Is(err, redis.Nil) {
		won, err := s.redis.SetNX(ctx, key, decision.Model, autoSessionTTL).Result()
		if err == nil && !won {
			if winner, err := s.redis.Get(ctx, key).Result(); err == nil && availability[winner].healthy {
				return AutoRouteDecision{Model: winner, Reason: "session_sticky", SkipAstra: request.SkipAstra}, nil
			}
		}
	}
	return decision, nil
}

var replaceAutoRouteSession = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
	return redis.call('PSETEX', KEYS[1], ARGV[3], ARGV[2])
end
return 0
`)

func autoRouteCandidates(group *Group, cfg AutoRouteConfig) []string {
	glm, gpt := AutoRouteModels(group)
	var order []string
	if cfg.Mode == "manual" {
		order = append([]string{cfg.ManualModel, cfg.PrimaryModel, autoPrimaryModel}, glm...)
	} else {
		order = append([]string{cfg.PrimaryModel, cfg.FallbackModel, autoPrimaryModel, autoFallbackModel}, glm...)
		order = append(order, gpt...)
	}
	seen := make(map[string]bool, len(order))
	candidates := make([]string, 0, len(order))
	for _, model := range order {
		if autoRouteFamily(model) == "" || seen[model] || !group.ModelAllowlist.Allows(model) {
			continue
		}
		seen[model] = true
		candidates = append(candidates, model)
	}
	return candidates
}

func chooseAutoRoute(group *Group, cfg AutoRouteConfig, candidates []string, availability map[string]autoRouteAvailability) AutoRouteDecision {
	if cfg.Mode == "manual" {
		if availability[cfg.ManualModel].healthy {
			return AutoRouteDecision{Model: cfg.ManualModel, Reason: "manual"}
		}
		reason := "manual_unavailable"
		if !group.ModelAllowlist.Allows(cfg.ManualModel) {
			reason = "manual_not_allowed"
		}
		for _, model := range candidates {
			if availability[model].healthy {
				return AutoRouteDecision{Model: model, Reason: reason}
			}
		}
		return AutoRouteDecision{Reason: reason}
	}

	var queued string
	for _, model := range candidates {
		state := availability[model]
		if state.free {
			reason := "smart_fallback"
			if model == cfg.PrimaryModel {
				reason = "smart_primary"
			}
			return AutoRouteDecision{Model: model, Reason: reason}
		}
		if queued == "" && state.healthy {
			queued = model
		}
	}
	if queued != "" {
		return AutoRouteDecision{Model: queued, Reason: "smart_all_busy"}
	}
	return AutoRouteDecision{Reason: "unavailable"}
}

func (s *OpenAIGatewayService) autoRouteAvailability(ctx context.Context, group *Group, models []string, req AutoRouteRequest) (map[string]autoRouteAvailability, error) {
	accounts, err := s.listSchedulableAccounts(ctx, &group.ID, group.Platform)
	if err != nil {
		return nil, err
	}
	loadRequests := make([]AccountWithConcurrency, 0, len(accounts))
	var eligible []*Account
	lookupParent := s.parentAccountLookup(ctx)
	for i := range accounts {
		account := &accounts[i]
		if !account.IsSchedulable() || !parentHealthyForShadow(account, lookupParent) ||
			s.isOpenAIProxyStreamQuarantined(ctx, account) ||
			(req.WebSocket && !s.isOpenAIAccountTransportCompatible(account, OpenAIUpstreamTransportResponsesWebsocketV2Ingress)) {
			continue
		}
		eligible = append(eligible, account)
		loadRequests = append(loadRequests, AccountWithConcurrency{ID: account.ID, MaxConcurrency: account.Concurrency})
	}
	var loads map[int64]*AccountLoadInfo
	if s.concurrencyService != nil && len(loadRequests) > 0 {
		loads, err = s.concurrencyService.GetAccountsLoadBatch(ctx, loadRequests)
		if err != nil {
			// Concurrency is advisory here. The real scheduler still enforces
			// slot acquisition and its configured bounded wait.
			loads = nil
		}
	}
	result := make(map[string]autoRouteAvailability, len(models))
	for _, model := range models {
		mapping, restricted := s.ResolveChannelMappingAndRestrict(ctx, &group.ID, model)
		if restricted || (req.SkipAstra && IsAstraModel(mapping.MappedModel)) || s.checkChannelPricingRestriction(ctx, &group.ID, mapping.MappedModel) {
			continue
		}
		for _, account := range eligible {
			if req.SkipAstra && IsAstraModel(resolveOpenAIAccountUpstreamModelForRequest(account, mapping.MappedModel, req.Compact)) {
				continue
			}
			if !isOpenAICompatibleAccountEligibleForRequest(ctx, account, group.Platform, mapping.MappedModel, req.Compact, req.Capability) ||
				s.isOpenAIAccountRequestRuntimeBlocked(account, mapping.MappedModel) {
				continue
			}
			state := result[model]
			state.healthy = true
			load := loads[account.ID]
			if account.Concurrency <= 0 || loads == nil || (load != nil && load.CurrentConcurrency < account.Concurrency) {
				state.free = true
			}
			result[model] = state
			if state.free {
				break
			}
		}
	}
	return result, nil
}
