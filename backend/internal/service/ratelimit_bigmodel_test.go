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
			name: "short rate limit with Retry-After and no runtime blocker", body: `{"error":{"code":"1303"}}`,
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

func TestBigModelTransient429(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformZhipu} {
		t.Run(platform, func(t *testing.T) {
			account := &Account{ID: 6, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://open.bigmodel.cn/api/coding/paas/v4"}}
			repo := &bigModel429TestRepo{}
			gateway := &OpenAIGatewayService{}
			limits := &RateLimitService{accountRepo: repo, runtimeBlocker: gateway}
			handle := func(code string, retry string) {
				limits.HandleUpstreamError(context.Background(), account, 429, http.Header{"Retry-After": {retry}}, []byte(fmt.Sprintf(`{"error":{"code":%q}}`, code)))
			}
			for _, code := range []string{"1305", "1234"} {
				handle(code, "90")
				require.False(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "glm-5.3"))
				require.False(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "glm-5.4"))
			}
			handle("1302", "")
			require.True(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "glm-5.3"))
			first, _ := gateway.transientAccountBlockUntil.Load(account.ID)
			handle("1303", "0.01")
			require.True(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "glm-5.4"))
			current, _ := gateway.transientAccountBlockUntil.Load(account.ID)
			require.Equal(t, first, current, "a later, shorter error must not shorten the cooldown")
			gateway.ClearAccountSchedulingBlock(account.ID)
			handle("1303", "0.05")
			require.True(t, gateway.isOpenAIAccountRequestRuntimeBlocked(account, "glm-5.4"))
			require.Eventually(t, func() bool { return !gateway.isOpenAIAccountRequestRuntimeBlocked(account, "glm-5.3") }, time.Second, 10*time.Millisecond)
			require.Zero(t, repo.rateLimitedCalls)
			require.Zero(t, repo.tempCalls)
			handle("1302", "60")
			require.Equal(t, 1, repo.rateLimitedCalls)
			require.WithinDuration(t, time.Now().Add(time.Minute), repo.lastRateLimitedAt, time.Second)
		})
	}
}

func TestBigModelWrappedExhaustion(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, platform := range []string{PlatformZhipu, PlatformOpenAI} {
		for _, status := range []int{400, 429, 500, 502} {
			for _, code := range []string{"1113", "1308", "1309", "1310"} {
				t.Run(fmt.Sprintf("%s/%d/%s", platform, status, code), func(t *testing.T) {
					account := &Account{ID: 46, Platform: platform, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://open.bigmodel.cn/api/coding/paas/v4", "account_mode": AccountModeCoding}}
					repo := &bigModel429TestRepo{}
					gateway := &OpenAIGatewayService{accountRepo: repo}
					limits := &RateLimitService{accountRepo: repo, runtimeBlocker: gateway}
					reset := now.Add(48 * time.Hour)
					body := []byte(fmt.Sprintf(`{"error":{"code":%q,"message":"%s 后可继续使用"}}`, code, reset.Format(time.RFC3339)))
					require.True(t, gateway.shouldFailoverOpenAIUpstreamResponse(account, status, "", body))
					limits.HandleUpstreamError(context.Background(), account, status, nil, body)
					require.Equal(t, 1, repo.tempCalls)
					require.Zero(t, repo.rateLimitedCalls)
					switch code {
					case "1113":
						if platform == PlatformZhipu {
							require.Equal(t, true, repo.lastExtraUpdates[cnExtraKey(PlatformZhipu, cnBalanceExtraSuffixLow)])
						}
						require.WithinDuration(t, time.Now().Add(20*time.Minute), repo.pausedUntil, time.Second)
					case "1309":
						require.WithinDuration(t, time.Now().Add(30*time.Minute), repo.pausedUntil, time.Second)
					default:
						require.True(t, reset.Equal(repo.pausedUntil))
					}
				})
			}
		}
	}
}

func TestBigModelNativeQuotaSnapshot(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(18 * time.Hour)
	snapshot := now.Add(time.Hour)
	account := &Account{Platform: PlatformZhipu, Type: AccountTypeAPIKey, Credentials: map[string]any{"account_mode": AccountModeCoding}, Extra: map[string]any{cnExtraKey(PlatformZhipu, cnExtraSuffix5hReset): snapshot.Format(time.RFC3339)}}
	require.True(t, isDomesticBigModelAccount(account))
	require.Equal(t, reset, bigModelQuotaReset(account, reset.Format(time.RFC3339), now))
	require.True(t, snapshot.Equal(bigModelQuotaReset(account, "no reset", now)))
}

func TestBigModelBadRequestScope(t *testing.T) {
	repo := &bigModel429TestRepo{}
	gateway := &OpenAIGatewayService{accountRepo: repo}
	limits := &RateLimitService{accountRepo: repo, runtimeBlocker: gateway}
	for _, tc := range []struct{ host, body string }{
		{"open.bigmodel.cn", `{"error":{"code":"1234"}}`},
		{"open.bigmodel.cn", `{"error":{"code":"1305"}}`},
		{"open.bigmodel.cn", `{"error":{"message":"invalid input 1310"},"input":{"error":{"code":"1310"}}}`},
		{"open.bigmodel.cn.example.org", `{"error":{"code":"1113"}}`},
	} {
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://" + tc.host + "/v4"}}
		require.False(t, gateway.shouldFailoverOpenAIUpstreamResponse(account, 400, "", []byte(tc.body)))
		limits.HandleUpstreamError(context.Background(), account, 400, nil, []byte(tc.body))
	}
	require.Zero(t, repo.rateLimitedCalls)
	require.Zero(t, repo.tempCalls)
}
