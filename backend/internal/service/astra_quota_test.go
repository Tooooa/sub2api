package service

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type astraSettingsStub struct {
	SettingRepository
	values map[string]string
}

func (s astraSettingsStub) GetMultiple(context.Context, []string) (map[string]string, error) {
	return s.values, nil
}

func TestAstraQuotaDefaultsWeekAndWriteInvalidation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 0, 30, 0, 0, astraQuotaZone)
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	var spent float64 = 499
	queries := 0
	quota := &AstraQuota{
		settings: astraSettingsStub{}, cache: rdb, now: func() time.Time { return now },
		spend: func(_ context.Context, id int64, start, end time.Time) (float64, error) {
			require.Equal(t, int64(17), id)
			require.Equal(t, "2026-11-30T00:00:00+08:00", start.Format(time.RFC3339))
			require.Equal(t, "2026-12-07T00:00:00+08:00", end.Format(time.RFC3339))
			queries++
			return spent, nil
		},
	}
	under, err := quota.Status(ctx, 17, RoleUser)
	require.NoError(t, err)
	require.Equal(t, 500.0, under.LimitUSD)
	require.Equal(t, 1.0, under.RemainingUSD)
	require.False(t, under.Exhausted())

	spent = 500
	cached, err := quota.Status(ctx, 17, RoleUser)
	require.NoError(t, err)
	require.False(t, cached.Exhausted())
	require.Equal(t, 1, queries)

	upstream := "GPT-6.2-ASTRA"
	quota.InvalidateUsage(ctx, &UsageLog{UserID: 17, Model: "alias", UpstreamModel: &upstream, ActualCost: 1, CreatedAt: now})
	full, err := quota.Status(ctx, 17, RoleUser)
	require.NoError(t, err)
	require.True(t, full.Exhausted())
	require.Equal(t, 0.0, full.RemainingUSD)
	require.Equal(t, 2, queries)

	admin, err := quota.Status(ctx, 17, RoleAdmin)
	require.NoError(t, err)
	require.True(t, admin.Unlimited)
	require.False(t, admin.Exhausted())
	require.Equal(t, 2, queries)
}

func TestAutoRouteAstraQuotaFallsBackAndAdminBypasses(t *testing.T) {
	ctx := context.Background()
	const astra = "gpt-6.2-astra"
	group := testAutoRouteGroup(autoPrimaryModel, autoFallbackModel, astra)
	routing := &AutoModelRouting{quota: &AstraQuota{
		now: time.Now, settings: astraSettingsStub{values: map[string]string{"astra_weekly_quota_usd:7": "500"}},
		spend: func(context.Context, int64, time.Time, time.Time) (float64, error) { return 500, nil },
	}}
	routing.probe = func(_ context.Context, _ *Group, models []string, request AutoRouteRequest) (map[string]autoRouteAvailability, error) {
		result := make(map[string]autoRouteAvailability)
		for _, model := range models {
			if model != autoPrimaryModel {
				result[model] = autoRouteAvailability{healthy: true, free: true}
			}
		}
		return result, nil
	}
	for _, mode := range []string{"manual", "smart"} {
		config := DefaultAutoRouteConfig()
		config.Mode, config.ManualModel, config.FallbackModel = mode, astra, astra
		store := &autoRouteTestSettings{rows: make(map[string]Setting)}
		routing.settings = store
		_, err := routing.Save(ctx, 7, config)
		require.NoError(t, err)
		ordinary, err := routing.Resolve(ctx, 7, group, AutoRouteRequest{UserRole: RoleUser})
		require.NoError(t, err)
		require.Equal(t, autoFallbackModel, ordinary.Model)
		require.True(t, ordinary.SkipAstra)
		admin, err := routing.Resolve(ctx, 7, group, AutoRouteRequest{UserRole: RoleAdmin})
		require.NoError(t, err)
		require.Equal(t, astra, admin.Model)
		require.False(t, admin.SkipAstra)
	}
}
