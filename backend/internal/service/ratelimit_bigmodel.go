package service

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const bigModelQuotaFallback = 30 * time.Minute

var bigModelResetTimestamp = regexp.MustCompile(`\b[0-9]{4}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}:[0-9]{2}(?:Z|[+-][0-9]{2}:[0-9]{2})?`)

// handleBigModel429 handles legacy OpenAI-compatible accounts that reach
// domestic BigModel directly. The provider is identified by the endpoint.
func (s *RateLimitService) handleBigModel429(ctx context.Context, account *Account, headers http.Header, body []byte) bool {
	if account == nil || account.Type != AccountTypeAPIKey || account.Platform != PlatformOpenAI {
		return false
	}
	upstream, err := url.Parse(account.GetOpenAIBaseURL())
	if err != nil || !strings.EqualFold(upstream.Hostname(), "open.bigmodel.cn") {
		return false
	}

	code := extractUpstreamErrorCode(body)
	now := time.Now()
	switch code {
	case "1302", "1305":
		if reset := parseRetryAfterResetTime(headers, now); reset != nil && reset.After(now) {
			s.notifyAccountSchedulingBlocked(account, *reset, "bigmodel_rate_limit")
			if err := s.accountRepo.SetRateLimited(ctx, account.ID, *reset); err != nil {
				slog.Warn("rate_limit_set_failed", "account_id", account.ID, "error", err)
			}
		} else {
			s.apply429FallbackRateLimit(ctx, account, "bigmodel_rate_limit")
		}
	case "1308", "1310", "1316", "1317", "1318", "1319", "1320", "1321":
		until := bigModelQuotaReset(extractUpstreamErrorMessage(body), now)
		s.setCNProviderTempUnschedulable(ctx, account, until, cnQuotaExhaustedReasonPrefix,
			cnQuotaExhaustedReasonPrefix+": BigModel "+code, "bigmodel_quota_exhausted")
	case "1113":
		until := now.Add(s.cnBalanceCooldownDuration())
		s.setCNProviderTempUnschedulable(ctx, account, until, cnBalanceLowReasonPrefix,
			cnBalanceLowReasonPrefix+": BigModel "+code, "bigmodel_balance_low")
	default:
		return false
	}
	return true
}

func bigModelQuotaReset(message string, now time.Time) time.Time {
	timestamp := strings.Replace(bigModelResetTimestamp.FindString(message), " ", "T", 1)
	reset, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		// The domestic endpoint reports unqualified reset times in UTC+8.
		reset, err = time.ParseInLocation("2006-01-02T15:04:05", timestamp, time.FixedZone("UTC+8", 8*60*60))
	}
	if err != nil || !reset.After(now) {
		return now.Add(bigModelQuotaFallback)
	}
	return reset
}
