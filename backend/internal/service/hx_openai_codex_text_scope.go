package service

// hx patch: keep a used-up Codex text allowance (5h / 7d) off image requests.
//
// An OpenAI OAuth account has two separate allowances upstream: the Codex text
// windows (5h, 7d) and the daily image window that chatgpt.com/backend-api/
// codex/images/* spends. Measured 12-10: with the 5h text window at 100%
// ("usage_limit_reached", allowed=false) the same account drew a picture on
// codex/images/generations (HTTP 200, imagegen_premium 0%). Upstream sub2api
// stops the whole account for either text signal, so images stop too:
//   - the 5h/7d quota auto-pause filters the account for every request;
//   - a text 429 sets the account-wide rate limit (and an in-memory block)
//     until the text window resets, and the account lists drop it in SQL.
// Here requests that go to codex/images skip the text auto-pause, and a text
// quota 429 is recorded on the "openai:codex_text" scope, which every OpenAI
// OAuth request except codex/images checks.

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

const (
	hxCodexTextRateLimitKey    = "openai:codex_text"
	hxCodexTextRateLimitReason = "openai_codex_text_quota"
)

type hxOpenAIImagesModelContextKey struct{}

// WithHxOpenAIImagesModel records, on a /v1/images/* request, the model the
// scheduler routes by, so the quota auto-pause can tell where it will go.
func WithHxOpenAIImagesModel(ctx context.Context, model string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, hxOpenAIImagesModelContextKey{}, strings.TrimSpace(model))
}

func hxOpenAIImagesModelFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	model, _ := ctx.Value(hxOpenAIImagesModelContextKey{}).(string)
	return model
}

// hxCodexDirectImageRequest reports whether this request, on this account,
// goes to codex/images and so spends the image allowance only.
func hxCodexDirectImageRequest(ctx context.Context, account *Account, requestedModel string) bool {
	if !isOpenAIOAuthAccount(account) || !OpenAIImagesEndpointFromContext(ctx) || isOpenAIImagesForceResponses(ctx) {
		return false
	}
	model := strings.TrimSpace(requestedModel)
	if model == "" {
		model = hxOpenAIImagesModelFromContext(ctx)
	}
	if model == "" {
		return false
	}
	return usesCodexDirectImages(account.GetMappedModel(model))
}

// hxSkipsCodexTextQuota: the 5h/7d auto-pause measures the text allowance,
// which a codex/images request does not spend.
func hxSkipsCodexTextQuota(ctx context.Context, account *Account) bool {
	return hxCodexDirectImageRequest(ctx, account, "")
}

// hxAppendCodexTextScope adds the text-allowance scope to the scopes an OpenAI
// OAuth request checks, unless the request goes to codex/images.
func hxAppendCodexTextScope(ctx context.Context, account *Account, requestedModel string, keys []string) []string {
	if !isOpenAIOAuthAccount(account) || hxCodexDirectImageRequest(ctx, account, requestedModel) {
		return keys
	}
	return append(keys, hxCodexTextRateLimitKey)
}

// hxCodexTextQuotaResetAt returns when a 429 that used up the Codex text
// allowance ends. ok is false for any other 429 (the image window, a short
// rate limit, no reset time), which keeps the upstream handling.
func hxCodexTextQuotaResetAt(headers http.Header, responseBody []byte) (time.Time, bool) {
	if isCodexImagegenLimitHeaders(headers) {
		return time.Time{}, false
	}
	now := time.Now()
	disposition, resetAt := classifyOpenAIOAuth429(headers, responseBody)
	if (disposition == openAIOAuth429Quota5h || disposition == openAIOAuth429Quota7d) && resetAt != nil && resetAt.After(now) {
		return *resetAt, true
	}
	if gjson.GetBytes(responseBody, "error.type").String() != "usage_limit_reached" {
		return time.Time{}, false
	}
	if resetUnix := parseOpenAIRateLimitResetTime(responseBody); resetUnix != nil {
		if at := time.Unix(*resetUnix, 0); at.After(now) {
			return at, true
		}
	}
	return time.Time{}, false
}

// HandleOpenAICodexTextQuota429 records a Codex text-allowance 429 on the
// text scope instead of rate-limiting the whole account. It returns false
// when the 429 is something else and the caller should go on as before.
func (s *RateLimitService) HandleOpenAICodexTextQuota429(ctx context.Context, account *Account, headers http.Header, responseBody []byte) bool {
	if s == nil || s.accountRepo == nil || !isOpenAIOAuthAccount(account) || account.IsShadow() {
		return false
	}
	if !account.ShouldHandleErrorCode(http.StatusTooManyRequests) {
		return false
	}
	resetAt, ok := hxCodexTextQuotaResetAt(headers, responseBody)
	if !ok {
		return false
	}
	persistOpenAI429PlanType(ctx, s.accountRepo, account, responseBody)
	s.persistOpenAICodexSnapshot(ctx, account, headers)
	notifyOpenAIAutoReset(account.ID)
	if err := s.accountRepo.SetModelRateLimit(ctx, account.ID, hxCodexTextRateLimitKey, resetAt, hxCodexTextRateLimitReason); err != nil {
		slog.Warn("openai_codex_text_rate_limit_set_failed", "account_id", account.ID, "error", err)
		return false
	}
	slog.Info("openai_codex_text_rate_limited", "account_id", account.ID, "scope", hxCodexTextRateLimitKey, "reset_at", resetAt, "reset_in", time.Until(resetAt).Truncate(time.Second))
	return true
}

// hxScopeOpenAITest429 keeps an account test's 429 on its own allowance: the
// image window on the image scope, the Codex text window on the text scope.
// It returns false for any other 429.
func hxScopeOpenAITest429(ctx context.Context, repo AccountRepository, account *Account, headers http.Header, responseBody []byte) bool {
	if repo == nil || !isOpenAIOAuthAccount(account) || account.IsShadow() {
		return false
	}
	scope, reason := hxCodexTextRateLimitKey, hxCodexTextRateLimitReason
	var resetAt time.Time
	if isCodexImagegenLimitHeaders(headers) {
		scope, reason = openAIImageGenerationRateLimitKey, openAIImageRateLimitReason
		resetAt = openAIImageRateLimitResetAt(headers, responseBody)
		if updates := buildCodexImagegenExtraUpdates(headers, time.Now()); len(updates) > 0 {
			_ = repo.UpdateExtra(ctx, account.ID, updates)
		}
	} else {
		at, ok := hxCodexTextQuotaResetAt(headers, responseBody)
		if !ok {
			return false
		}
		resetAt = at
	}
	if err := repo.SetModelRateLimit(ctx, account.ID, scope, resetAt, reason); err != nil {
		slog.Warn("openai_test_scope_rate_limit_set_failed", "account_id", account.ID, "scope", scope, "error", err)
		return false
	}
	slog.Info("openai_test_scope_rate_limited", "account_id", account.ID, "scope", scope, "reset_at", resetAt)
	return true
}

// hxReconcileScoped429 is reconcileOpenAI429State for a 429 that
// hxScopeOpenAITest429 keeps on one allowance: the limit goes on that scope,
// and a stale error status is cleared as upstream does.
func (s *AccountTestService) hxReconcileScoped429(ctx context.Context, account *Account, headers http.Header, body []byte) bool {
	if s == nil || !hxScopeOpenAITest429(ctx, s.accountRepo, account, headers, body) {
		return false
	}
	if account.Status == StatusError {
		if err := s.accountRepo.ClearError(ctx, account.ID); err == nil {
			account.Status = StatusActive
			account.ErrorMessage = ""
		}
	}
	return true
}
