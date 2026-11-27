//go:build integration

package repository

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type bigModelLimitedUpstream struct{ service.HTTPUpstream }

func (bigModelLimitedUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"code":"1302","message":"请求频率过高"}}`)), Request: req}, nil
}

func TestBigModelShort429SurvivesOutboxRebuild(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	client := testEntClient(t)
	cache := NewSchedulerCache(rdb)
	accounts := NewAccountRepository(client, integrationDB, cache)
	groups := NewGroupRepository(client, integrationDB)
	outbox := NewSchedulerOutboxRepository(integrationDB)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.Scheduling.OutboxPollIntervalSeconds = 1
	cfg.Gateway.Scheduling.FullRebuildIntervalSeconds = 300
	snap := service.NewSchedulerSnapshotService(cache, outbox, accounts, groups, cfg)
	limits := service.NewRateLimitService(accounts, nil, cfg, nil, nil)
	concurrency := service.NewConcurrencyService(NewConcurrencyCache(rdb, 5, 30))
	gw := service.NewOpenAIGatewayService(accounts, nil, nil, nil, nil, nil, nil, cfg, snap, concurrency, nil, limits, nil, bigModelLimitedUpstream{}, nil, nil, nil, nil, nil, nil, nil, nil)
	group := &service.Group{Name: "bigmodel-" + time.Now().Format("150405.000000"), Platform: "openai", Status: "active", RateMultiplier: 1, SubscriptionType: "standard"}
	require.NoError(t, groups.Create(ctx, group))
	create := func(name string, priority int) *service.Account {
		a := &service.Account{Name: name, Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, Concurrency: 5, Priority: priority,
			Credentials: map[string]any{"api_key": "fixture", "base_url": "https://open.bigmodel.cn/api/coding/paas/v4", "model_mapping": map[string]any{"glm-5.3": "glm-5.3"}},
			Extra:       map[string]any{"openai_responses_mode": "force_chat_completions"}}
		require.NoError(t, accounts.Create(ctx, a))
		require.NoError(t, accounts.BindGroups(ctx, a.ID, []int64{group.ID}))
		return a
	}
	primary := create("primary", 1)
	spare := create("spare", 6)
	pick := func() int64 {
		t.Helper()
		selected, _, err := gw.SelectAccountWithSchedulerForCapability(ctx, &group.ID, "", "", "glm-5.3", nil, service.OpenAIUpstreamTransportAny, service.OpenAIEndpointCapabilityChatCompletions, false, false, true, "openai")
		require.NoError(t, err)
		require.NotNil(t, selected)
		if selected.ReleaseFunc != nil {
			defer selected.ReleaseFunc()
		}
		return selected.Account.ID
	}
	waitConsumed := func(id int64) {
		t.Helper()
		require.Eventually(t, func() bool {
			seen, err := cache.GetOutboxWatermark(ctx)
			return err == nil && seen >= id
		}, 3*time.Second, 30*time.Millisecond)
	}
	initial, err := outbox.MaxID(ctx)
	require.NoError(t, err)
	snap.Start()
	t.Cleanup(snap.Stop)
	waitConsumed(initial)
	require.Equal(t, primary.ID, pick())
	body := []byte(`{"model":"glm-5.3","messages":[{"role":"user","content":"test"}]}`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(body))
	start := time.Now()
	_, err = gw.ForwardAsChatCompletions(ctx, c, primary, body, "", "")
	var failover *service.UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, spare.ID, pick(), "short cooldown must survive reloading an account without DB cooldown fields")
	after, err := outbox.MaxID(ctx)
	require.NoError(t, err)
	require.Equal(t, initial, after, "short cooldown must not enqueue account_changed")
	// An unrelated group update forces the same eligible-only snapshot rebuild as production.
	var event int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "INSERT INTO scheduler_outbox(event_type,group_id) VALUES ($1,$2) RETURNING id", service.SchedulerOutboxEventGroupChanged, group.ID).Scan(&event))
	waitConsumed(event)
	bucket := service.SchedulerBucket{GroupID: group.ID, Platform: "openai", Mode: service.SchedulerModeSingle}
	members, hit, err := cache.GetSnapshot(ctx, bucket)
	require.NoError(t, err)
	require.True(t, hit)
	ids := make([]int64, 0, len(members))
	for _, a := range members {
		ids = append(ids, a.ID)
	}
	require.Contains(t, ids, primary.ID)
	require.Equal(t, spare.ID, pick())
	row, err := accounts.GetByID(ctx, primary.ID)
	require.NoError(t, err)
	require.Nil(t, row.RateLimitResetAt)
	require.Nil(t, row.TempUnschedulableUntil)
	require.Eventually(t, func() bool { return pick() == primary.ID }, 6*time.Second, 100*time.Millisecond)
	require.Less(t, time.Since(start), 8*time.Second, "recovery must precede the 300s full rebuild")
}
