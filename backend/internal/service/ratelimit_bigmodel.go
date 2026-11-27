package service

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

const bigModelQuotaFallback = 30 * time.Minute

var bigModelResetTimestamp = regexp.MustCompile(`\b[0-9]{4}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}:[0-9]{2}(?:Z|[+-][0-9]{2}:[0-9]{2})?`)

func isDomesticBigModelAccount(account *Account) bool {
	if account == nil || account.Type != AccountTypeAPIKey || (account.Platform != PlatformOpenAI && account.Platform != PlatformZhipu) {
		return false
	}
	upstream, err := url.Parse(account.GetOpenAIBaseURL())
	return err == nil && strings.EqualFold(upstream.Hostname(), "open.bigmodel.cn")
}

// Only the provider's structured business code can change account state.
func bigModelErrorCode(body []byte) string {
	return gjson.GetBytes(body, "error.code").String()
}

func bigModelQuotaCode(code string) bool {
	switch code {
	case "1308", "1310", "1316", "1317", "1318", "1319", "1320", "1321":
		return true
	}
	return false
}

func bigModelAccountExhausted(code string) bool {
	return code == "1113" || code == "1309" || bigModelQuotaCode(code)
}

func (s *RateLimitService) handleBigModelError(ctx context.Context, account *Account, status int, headers http.Header, body []byte) bool {
	if status < 400 || status > 599 || !isDomesticBigModelAccount(account) {
		return false
	}
	code := bigModelErrorCode(body)
	now := time.Now()
	switch {
	case bigModelQuotaCode(code):
		until := bigModelQuotaReset(account, extractUpstreamErrorMessage(body), now)
		s.setCNProviderTempUnschedulable(ctx, account, until, cnQuotaExhaustedReasonPrefix,
			cnQuotaExhaustedReasonPrefix+": BigModel "+code, "bigmodel_quota_exhausted")
	case code == "1309":
		s.setCNProviderTempUnschedulable(ctx, account, now.Add(bigModelQuotaFallback), cnQuotaExhaustedReasonPrefix,
			cnQuotaExhaustedReasonPrefix+": BigModel 1309", "bigmodel_plan_expired")
	case code == "1113":
		if account.IsCNProvider() {
			s.handleCNProviderInsufficientBalance(ctx, account, extractUpstreamErrorMessage(body))
			return true
		}
		s.setCNProviderTempUnschedulable(ctx, account, now.Add(s.cnBalanceCooldownDuration()), cnBalanceLowReasonPrefix,
			cnBalanceLowReasonPrefix+": BigModel 1113", "bigmodel_balance_low")
	case status == http.StatusTooManyRequests && (code == "1302" || code == "1303"):
		reset := parseRetryAfterResetTime(headers, now)
		if reset == nil || !reset.After(now) {
			cooldown, enabled := s.get429FallbackCooldown(ctx, account)
			if !enabled {
				return true
			}
			until := now.Add(cooldown)
			reset = &until
		}
		// A short persistent block rebuilds the eligible-only bucket while the
		// account is cold. Expiration emits no outbox event to restore membership.
		if reset.Sub(now) < time.Minute {
			if blocker, ok := s.runtimeBlocker.(interface{ blockTransientAccountScheduling(int64, time.Time) }); ok {
				blocker.blockTransientAccountScheduling(account.ID, *reset)
				return true
			}
		}
		s.notifyAccountSchedulingBlocked(account, *reset, "bigmodel_rate_limit")
		setRateLimited := s.accountRepo.SetRateLimited
		if extender, ok := s.accountRepo.(accountRateLimitExtender); ok {
			setRateLimited = extender.SetRateLimitedIfLater
		}
		if err := setRateLimited(ctx, account.ID, *reset); err != nil {
			slog.Warn("rate_limit_set_failed", "account_id", account.ID, "error", err)
		}
	case status == http.StatusTooManyRequests && (code == "1305" || code == "1234"):
		// Model congestion and a transient network failure only affect this request.
	default:
		return false
	}
	return true
}

func bigModelQuotaReset(account *Account, message string, now time.Time) time.Time {
	timestamp := strings.Replace(bigModelResetTimestamp.FindString(message), " ", "T", 1)
	reset, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		// The domestic endpoint reports unqualified reset times in UTC+8.
		reset, err = time.ParseInLocation("2006-01-02T15:04:05", timestamp, time.FixedZone("UTC+8", 8*60*60))
	}
	if err != nil || !reset.After(now) {
		if snapshot := cnProviderQuotaSnapshotReset(account, now); snapshot != nil {
			return *snapshot
		}
		return now.Add(bigModelQuotaFallback)
	}
	return reset
}
