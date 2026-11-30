package service

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type autoRouteTestSettings struct {
	SettingRepository
	mu   sync.Mutex
	rows map[string]Setting
}

func (s *autoRouteTestSettings) Get(_ context.Context, key string) (*Setting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if row, ok := s.rows[key]; ok {
		return &row, nil
	}
	return nil, ErrSettingNotFound
}

func (s *autoRouteTestSettings) Set(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[key] = Setting{Key: key, Value: value, UpdatedAt: time.Now()}
	return nil
}

func testAutoRouteGroup(models ...string) *Group {
	return &Group{ID: 4, Platform: PlatformOpenAI, ModelAllowlist: GroupModelAllowlist{
		Enabled: true, Models: append([]string{AutoModel}, models...),
	}}
}

func TestAutoRouteSmartAndManualSelection(t *testing.T) {
	group := testAutoRouteGroup(autoPrimaryModel, autoFallbackModel, "glm-5.3", "gpt-image-2")
	config := DefaultAutoRouteConfig()
	probe := map[string]autoRouteAvailability{
		autoPrimaryModel:  {healthy: true, free: true},
		autoFallbackModel: {healthy: true, free: true},
		"glm-5.3":         {healthy: true, free: true},
	}
	candidates := autoRouteCandidates(group, config)
	require.Equal(t, []string{autoPrimaryModel, autoFallbackModel, "glm-5.3"}, candidates)
	require.Equal(t, AutoRouteDecision{Model: autoPrimaryModel, Reason: "smart_primary"}, chooseAutoRoute(group, config, candidates, probe))

	probe[autoPrimaryModel] = autoRouteAvailability{healthy: true}
	require.Equal(t, AutoRouteDecision{Model: autoFallbackModel, Reason: "smart_fallback"}, chooseAutoRoute(group, config, candidates, probe))
	delete(probe, autoPrimaryModel)
	require.Equal(t, AutoRouteDecision{Model: autoFallbackModel, Reason: "smart_fallback"}, chooseAutoRoute(group, config, candidates, probe))
	probe[autoPrimaryModel] = autoRouteAvailability{healthy: true}

	config.Mode, config.ManualModel = "manual", autoFallbackModel
	probe[autoFallbackModel] = autoRouteAvailability{healthy: true}
	require.Equal(t, AutoRouteDecision{Model: autoFallbackModel, Reason: "manual"}, chooseAutoRoute(group, config, candidates, probe))
	delete(probe, autoFallbackModel)
	require.Equal(t, AutoRouteDecision{Model: autoPrimaryModel, Reason: "manual_unavailable"}, chooseAutoRoute(group, config, candidates, probe))
	group = testAutoRouteGroup(autoPrimaryModel, "glm-5.3")
	candidates = autoRouteCandidates(group, config)
	require.Equal(t, []string{autoPrimaryModel, "glm-5.3"}, candidates)
	require.Equal(t, AutoRouteDecision{Model: autoPrimaryModel, Reason: "manual_not_allowed"}, chooseAutoRoute(group, config, candidates, probe))
}

func TestAutoRouteSessionSwitchAcrossSlots(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	settings := &autoRouteTestSettings{rows: make(map[string]Setting)}
	probe := func(ctx context.Context, group *Group, models []string, request AutoRouteRequest) (map[string]autoRouteAvailability, error) {
		out := map[string]autoRouteAvailability{}
		for _, model := range models {
			out[model] = autoRouteAvailability{healthy: true, free: model != autoPrimaryModel}
		}
		return out, nil
	}
	first := &AutoModelRouting{settings: settings, redis: rdb, probe: probe, memory: map[int64]autoRouteMemoryEntry{}}
	second := &AutoModelRouting{settings: settings, redis: rdb, probe: probe, memory: map[int64]autoRouteMemoryEntry{}}
	first.StartInvalidation(ctx)
	second.StartInvalidation(ctx)
	require.Eventually(t, func() bool { return first.listening.Load() && second.listening.Load() }, time.Second, time.Millisecond)
	group := testAutoRouteGroup(autoPrimaryModel, autoFallbackModel, "glm-5.3")
	request := AutoRouteRequest{Session: "same-client-session"}
	decision, err := first.Resolve(ctx, 42, group, request)
	require.NoError(t, err)
	require.Equal(t, AutoRouteDecision{Model: autoFallbackModel, Reason: "smart_fallback"}, decision)
	decision, err = second.Resolve(ctx, 42, group, request)
	require.NoError(t, err)
	require.Equal(t, AutoRouteDecision{Model: autoFallbackModel, Reason: "session_sticky"}, decision)

	config := DefaultAutoRouteConfig()
	config.PrimaryModel = "glm-5.3"
	_, err = first.Save(ctx, 42, config)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		second.mu.Lock()
		defer second.mu.Unlock()
		_, stale := second.memory[42]
		return !stale
	}, time.Second, time.Millisecond)
	decision, err = second.Resolve(ctx, 42, group, request)
	require.NoError(t, err)
	require.Equal(t, AutoRouteDecision{Model: "glm-5.3", Reason: "smart_primary"}, decision)
	decision, err = second.Resolve(ctx, 43, group, request)
	require.NoError(t, err)
	require.Equal(t, AutoRouteDecision{Model: autoFallbackModel, Reason: "smart_fallback"}, decision)
}

func TestAutoRouteValidationAndSession(t *testing.T) {
	group := testAutoRouteGroup(autoPrimaryModel, autoFallbackModel, "gpt-image-2", "gpt-realtime", "codex-auto-review")
	glm, gpt := AutoRouteModels(group)
	require.Equal(t, []string{autoPrimaryModel}, glm)
	require.Equal(t, []string{autoFallbackModel, "codex-auto-review"}, gpt)
	config := DefaultAutoRouteConfig()
	for _, model := range []string{"AUTO", "gpt-image-2", "gpt-realtime", "gpt-does-not-exist"} {
		candidate := config
		candidate.ManualModel = model
		require.Error(t, candidate.Validate(group, config), model)
	}
	require.Equal(t, "header", AutoRouteSession(http.Header{"X-Session-Id": {"header"}}, []byte(`{"prompt_cache_key":"body"}`)))
	require.Equal(t, "metadata", AutoRouteSession(nil, []byte(`{"metadata":{"user_id":"metadata"}}`)))
}
