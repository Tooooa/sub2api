//go:build unit

package service

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type bigModel429TestRepo struct {
	rateLimitAccountRepoStub
	pausedUntil time.Time
}

func (r *bigModel429TestRepo) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	r.pausedUntil = until
	return r.rateLimitAccountRepoStub.SetTempUnschedulable(ctx, id, until, reason)
}

func TestBigModel429SchedulesByBusinessCode(t *testing.T) {
	beijing := time.FixedZone("UTC+8", 8*60*60)
	quotaReset := time.Now().In(beijing).Add(36 * time.Hour).Truncate(time.Second)
	quotaBody := fmt.Sprintf(`{"error":{"code":"1310","message":"已达到使用上限，将在 %s 恢复"}}`,
		quotaReset.Format("2006-01-02 15:04:05"))
	tests := []struct {
		name       string
		endpoint   string
		body       string
		retryAfter string
		pause      time.Duration
		reason     string
		rateLimit  time.Duration
	}{
		{
			name: "short rate limit", body: `{"error":{"code":1302}}`,
			rateLimit: 5 * time.Second,
		},
		{
			name: "short rate limit with Retry-After", body: `{"error":{"code":"1305"}}`,
			retryAfter: "12", rateLimit: 12 * time.Second,
		},
		{
			name: "quota exhausted with reset timestamp", body: quotaBody,
			retryAfter: "5", pause: 36 * time.Hour, reason: cnQuotaExhaustedReasonPrefix,
		},
		{
			name: "quota exhausted without timestamp", body: `{"error":{"code":"1317"}}`,
			pause: 30 * time.Minute, reason: cnQuotaExhaustedReasonPrefix,
		},
		{
			name:  "quota exhausted with expired timestamp",
			body:  `{"error":{"code":"1308","message":"额度在 2020-01-02 15:04:05 恢复"}}`,
			pause: 30 * time.Minute, reason: cnQuotaExhaustedReasonPrefix,
		},
		{
			name: "balance exhausted", body: `{"error":{"code":"1113"}}`,
			pause: 20 * time.Minute, reason: cnBalanceLowReasonPrefix,
		},
		{
			name: "unknown business code", body: `{"error":{"code":"1311"}}`,
			rateLimit: 5 * time.Second,
		},
		{
			name: "unrelated provider uses legacy fallback", body: quotaBody,
			endpoint: "https://open.bigmodel.cn.example.org/v1", rateLimit: 5 * time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			endpoint := tt.endpoint
			if endpoint == "" {
				endpoint = "https://open.bigmodel.cn/api/coding/paas/v4"
			}
			account := &Account{
				ID: 57, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"base_url": endpoint},
			}
			repo := &bigModel429TestRepo{}
			svc := &RateLimitService{accountRepo: repo}
			headers := make(http.Header)
			if tt.retryAfter != "" {
				headers.Set("Retry-After", tt.retryAfter)
			}
			start := time.Now()
			require.False(t, svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, headers, []byte(tt.body)))
			require.Zero(t, repo.setErrorCalls)
			if tt.pause > 0 {
				require.Equal(t, 1, repo.tempCalls)
				require.Equal(t, account.ID, repo.lastTempID)
				require.Contains(t, repo.lastTempReason, tt.reason)
				require.WithinDuration(t, start.Add(tt.pause), repo.pausedUntil, 2*time.Second)
				if tt.body == quotaBody {
					require.True(t, quotaReset.Equal(repo.pausedUntil))
				}
				require.Zero(t, repo.rateLimitedCalls)
			} else {
				require.Zero(t, repo.tempCalls)
				require.Equal(t, 1, repo.rateLimitedCalls)
				require.WithinDuration(t, start.Add(tt.rateLimit), repo.lastRateLimitedAt, time.Second)
			}
		})
	}
}
