package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	astraQuotaSetting = "astra_weekly_quota_usd"
	defaultAstraQuota = 500.0
	astraQuotaTTL     = 45 * time.Second
)

var astraQuotaZone = time.FixedZone("Asia/Shanghai", 8*60*60)

type AstraQuotaStatus struct {
	LimitUSD     float64   `json:"limit_usd"`
	UsedUSD      float64   `json:"used_usd"`
	RemainingUSD float64   `json:"remaining_usd"`
	Unlimited    bool      `json:"unlimited"`
	ResetAt      time.Time `json:"reset_at"`
}

func (q AstraQuotaStatus) Exhausted() bool {
	return !q.Unlimited && q.UsedUSD >= q.LimitUSD
}

func (q AstraQuotaStatus) Message() string {
	return fmt.Sprintf("本周 Astra 模型个人额度已用完（$%.2f / $%.2f，将于北京时间 %s 重置），请改用 gpt-6.2-sol、glm-5.4 或 auto",
		q.UsedUSD, q.LimitUSD, q.ResetAt.Format("01月02日 15:04"))
}

func IsAstraModel(model string) bool { return strings.Contains(strings.ToLower(model), "astra") }

func astraWeek(t time.Time) (time.Time, time.Time) {
	local := t.In(astraQuotaZone)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, astraQuotaZone)
	start := midnight.AddDate(0, 0, -((int(local.Weekday()) + 6) % 7))
	return start, start.AddDate(0, 0, 7)
}

func astraKey(userID int64, start time.Time) string {
	return fmt.Sprintf("astra_quota:week:%s:user:%d", start.Format("2006-01-02"), userID)
}

type AstraQuota struct {
	settings SettingRepository
	cache    *redis.Client
	spend    func(context.Context, int64, time.Time, time.Time) (float64, error)
	now      func() time.Time
}

func NewAstraQuota(settings SettingRepository, cache *redis.Client, db *sql.DB) *AstraQuota {
	return &AstraQuota{settings: settings, cache: cache, now: time.Now,
		spend: func(ctx context.Context, userID int64, start, end time.Time) (float64, error) {
			var spent float64
			err := db.QueryRowContext(ctx, `SELECT COALESCE(SUM(actual_cost), 0)
				FROM usage_logs
				WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
				AND lower(COALESCE(NULLIF(btrim(upstream_model), ''), model)) LIKE '%astra%'`,
				userID, start, end).Scan(&spent)
			return spent, err
		},
	}
}

var refillAstraQuota = redis.NewScript(`
if (redis.call('GET', KEYS[1]) or '') == ARGV[1] then
	return redis.call('PSETEX', KEYS[1], ARGV[3], ARGV[2])
end
return 0
`)

func (q *AstraQuota) Status(ctx context.Context, userID int64, role string) (AstraQuotaStatus, error) {
	if q == nil {
		return AstraQuotaStatus{Unlimited: true}, nil
	}
	start, end := astraWeek(q.now())
	status := AstraQuotaStatus{LimitUSD: defaultAstraQuota, ResetAt: end}
	if role != RoleUser {
		status.Unlimited = true
		return status, nil
	}
	key := astraKey(userID, start)
	var observed string
	var cacheReadable bool
	if q.cache != nil {
		raw, err := q.cache.Get(ctx, key).Result()
		observed, cacheReadable = raw, err == nil || errors.Is(err, redis.Nil)
		var cached AstraQuotaStatus
		if err == nil && json.Unmarshal([]byte(raw), &cached) == nil && cached.ResetAt.Equal(end) {
			return cached, nil
		}
	}
	override := fmt.Sprintf("%s:%d", astraQuotaSetting, userID)
	config, err := q.settings.GetMultiple(ctx, []string{astraQuotaSetting, override})
	if err != nil {
		return status, err
	}
	for _, candidate := range []string{astraQuotaSetting, override} {
		if value, err := strconv.ParseFloat(strings.TrimSpace(config[candidate]), 64); err == nil && value > 0 && !math.IsInf(value, 0) {
			status.LimitUSD = value
		}
	}
	status.UsedUSD, err = q.spend(ctx, userID, start, end)
	if err != nil {
		return status, err
	}
	status.RemainingUSD = math.Max(0, status.LimitUSD-status.UsedUSD)
	if cacheReadable {
		payload, err := json.Marshal(status)
		if err != nil {
			return status, err
		}
		// A completed write fences an older SQL read before it can refill Redis.
		if refilled, err := refillAstraQuota.Run(ctx, q.cache, []string{key}, observed, payload, astraQuotaTTL.Milliseconds()).Result(); err == nil && refilled == int64(0) {
			status.UsedUSD, err = q.spend(ctx, userID, start, end)
			status.RemainingUSD = math.Max(0, status.LimitUSD-status.UsedUSD)
			return status, err
		}
	}
	return status, nil
}

// InvalidateUsage runs after the usage insert has completed. Discarding the
// cached total preserves idempotency for duplicate usage-log writes.
func (q *AstraQuota) InvalidateUsage(ctx context.Context, log *UsageLog) {
	if q == nil || q.cache == nil || log == nil || log.ActualCost == 0 {
		return
	}
	model := log.Model
	if log.UpstreamModel != nil {
		model = upstreamSentModel(model, *log.UpstreamModel)
	}
	if !IsAstraModel(model) {
		return
	}
	at := log.CreatedAt
	if at.IsZero() {
		at = q.now()
	}
	start, _ := astraWeek(at)
	cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := q.cache.Set(cacheCtx, astraKey(log.UserID, start), fmt.Sprintf("invalid:%d", time.Now().UnixNano()), astraQuotaTTL).Err(); err != nil {
		slog.Warn("invalidate Astra quota", "user_id", log.UserID, "error", err)
	}
}

type astraQuotaContextKey struct{}

func WithAstraQuotaExhausted(ctx context.Context) context.Context {
	return context.WithValue(ctx, astraQuotaContextKey{}, true)
}

func astraQuotaExhausted(ctx context.Context) bool {
	return ctx != nil && ctx.Value(astraQuotaContextKey{}) == true
}

// ResolveOpenAICompatUpstreamModel mirrors the mapping for Chat and Messages.
func ResolveOpenAICompatUpstreamModel(account *Account, model, fallback string) string {
	model = NormalizeOpenAICompatRequestedModel(model)
	return normalizeOpenAIModelForUpstream(account, resolveOpenAIForwardModel(account, model, strings.TrimSpace(fallback)))
}
