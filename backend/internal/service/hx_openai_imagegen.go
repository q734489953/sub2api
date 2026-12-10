package service

// hx patch: keep the ChatGPT image allowance apart from Codex text usage.
//
// chatgpt.com/backend-api/codex/images/* spends a separate daily image
// allowance. Its responses carry x-codex-active-limit: imagegen_premium and a
// 1440-minute primary window, and a used-up allowance answers 429 "The usage
// limit has been reached" without naming an image model. Upstream sub2api read
// both as Codex 5h/7d usage, so a used-up image allowance rate-limited or
// auto-paused the whole account and stopped its text models, which still
// worked.
//
// Everything lives in this file; upstream files only call in through small
// hooks marked "hx patch", so the patch rebases onto new releases easily.

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const codexActiveLimitHeader = "x-codex-active-limit"

// codexImagegenSnapshotThrottle limits image-allowance writes per account,
// apart from the Codex usage throttle so image traffic never delays a text
// snapshot.
var codexImagegenSnapshotThrottle = newAccountWriteThrottle(openAICodexSnapshotPersistMinInterval)

// isCodexImagegenLimitHeaders reports whether x-codex-* headers describe the
// image allowance rather than Codex usage.
func isCodexImagegenLimitHeaders(headers http.Header) bool {
	if headers == nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(headers.Get(codexActiveLimitHeader))), "imagegen")
}

// buildCodexImagegenExtraUpdates records the image allowance in its own
// codex_imagegen_* fields. Returns nil for headers that are not about it.
func buildCodexImagegenExtraUpdates(headers http.Header, now time.Time) map[string]any {
	if !isCodexImagegenLimitHeaders(headers) {
		return nil
	}
	used, err := strconv.ParseFloat(strings.TrimSpace(headers.Get("x-codex-primary-used-percent")), 64)
	if err != nil {
		return nil
	}
	updates := map[string]any{
		"codex_imagegen_limit":        strings.TrimSpace(headers.Get(codexActiveLimitHeader)),
		"codex_imagegen_used_percent": used,
		"codex_imagegen_updated_at":   now.Format(time.RFC3339),
	}
	if minutes, err := strconv.Atoi(strings.TrimSpace(headers.Get("x-codex-primary-window-minutes"))); err == nil && minutes > 0 {
		updates["codex_imagegen_window_minutes"] = minutes
	}
	if resetAt, err := strconv.ParseInt(strings.TrimSpace(headers.Get("x-codex-primary-reset-at")), 10, 64); err == nil && resetAt > 0 {
		updates["codex_imagegen_reset_at"] = time.Unix(resetAt, 0).In(now.Location()).Format(time.RFC3339)
	} else if after, err := strconv.ParseInt(strings.TrimSpace(headers.Get("x-codex-primary-reset-after-seconds")), 10, 64); err == nil && after >= 0 {
		updates["codex_imagegen_reset_at"] = now.Add(time.Duration(after) * time.Second).Format(time.RFC3339)
	}
	return updates
}

// updateCodexImagegenSnapshot stores the image allowance seen on a response.
func (s *OpenAIGatewayService) updateCodexImagegenSnapshot(accountID int64, headers http.Header) {
	if s == nil || s.accountRepo == nil {
		return
	}
	now := time.Now()
	updates := buildCodexImagegenExtraUpdates(headers, now)
	if len(updates) == 0 {
		return
	}
	if !codexImagegenSnapshotThrottle.Allow(accountID, now) {
		return
	}
	go func() {
		updateCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.accountRepo.UpdateExtra(updateCtx, accountID, updates); err != nil {
			slog.Warn("openai_codex_imagegen_snapshot_persist_failed", "account_id", accountID, "error", err)
		}
	}()
}

// openAIImagesCodexDirectRequestContextKey marks a request sent straight to
// chatgpt.com/backend-api/codex/images/*, which draws on the image allowance
// only (no text model is involved).
type openAIImagesCodexDirectRequestContextKey struct{}

func withOpenAIImagesCodexDirectRequest(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIImagesCodexDirectRequestContextKey{}, true)
}

func isOpenAIImagesCodexDirectRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	direct, _ := ctx.Value(openAIImagesCodexDirectRequestContextKey{}).(bool)
	return direct
}

// HandleOpenAIImageQuota429 records a 429 from the codex/images endpoint on
// the image scope only, until the reset the upstream gave, and stores the
// image allowance. The account's text models stay schedulable.
func (s *RateLimitService) HandleOpenAIImageQuota429(ctx context.Context, account *Account, statusCode int, headers http.Header, responseBody []byte) bool {
	if s == nil || account == nil || s.accountRepo == nil {
		return false
	}
	if account.Platform != PlatformOpenAI || statusCode != http.StatusTooManyRequests {
		return false
	}
	if !account.ShouldHandleErrorCode(statusCode) {
		slog.Info("openai_image_rate_limit_skipped_by_error_code_policy", "account_id", account.ID, "status_code", statusCode)
		return false
	}
	resetAt := openAIImageRateLimitResetAt(headers, responseBody)
	if err := s.accountRepo.SetModelRateLimit(ctx, account.ID, openAIImageGenerationRateLimitKey, resetAt, openAIImageRateLimitReason); err != nil {
		slog.Warn("openai_image_rate_limit_set_model_rate_limit_failed", "account_id", account.ID, "scope", openAIImageGenerationRateLimitKey, "error", err)
	} else {
		slog.Info("openai_image_rate_limited", "account_id", account.ID, "scope", openAIImageGenerationRateLimitKey, "reset_at", resetAt, "reset_in", time.Until(resetAt).Truncate(time.Second))
	}
	if updates := buildCodexImagegenExtraUpdates(headers, time.Now()); len(updates) > 0 {
		if err := s.accountRepo.UpdateExtra(ctx, account.ID, updates); err != nil {
			slog.Warn("openai_codex_imagegen_snapshot_persist_failed", "account_id", account.ID, "error", err)
		}
	}
	return true
}

// RecoverAccountAfterSuccessfulModelTest is RecoverAccountAfterSuccessfulTest
// for a test that ran testedModel. The account's text and image allowances are
// separate, so a passing text model keeps the image-generation limit and a
// passing image model keeps the Codex text limit.
func (s *RateLimitService) RecoverAccountAfterSuccessfulModelTest(ctx context.Context, accountID int64, testedModel string) (*SuccessfulTestRecoveryResult, error) {
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	// The other allowance is not shown to be back by this test.
	other := openAIImageGenerationRateLimitKey
	if isOpenAIImageGenerationModel(testedModel) {
		other = hxCodexTextRateLimitKey
	}
	keep := activeModelScopesToKeep(account, []string{other})
	if len(keep) == 0 {
		return s.RecoverAccountAfterSuccessfulTest(ctx, accountID)
	}
	if account.Status != StatusError && !hasRecoverableRuntimeStateExcept(account, keep) {
		return &SuccessfulTestRecoveryResult{}, nil
	}
	result, err := s.RecoverAccountAfterSuccessfulTest(ctx, accountID)
	if err != nil {
		return result, err
	}
	s.restoreModelScopes(ctx, account, keep)
	return result, nil
}

// restoreModelScopes puts back model-level limits that a full clear removed.
func (s *RateLimitService) restoreModelScopes(ctx context.Context, account *Account, keep map[string]bool) {
	for scope := range keep {
		resetAt := account.modelRateLimitResetAt(scope)
		if resetAt == nil || !time.Now().Before(*resetAt) {
			continue
		}
		reason := account.modelRateLimitReason(scope)
		if err := s.accountRepo.SetModelRateLimit(ctx, account.ID, scope, *resetAt, reason); err != nil {
			slog.Warn("model_rate_limit_restore_failed", "account_id", account.ID, "scope", scope, "error", err)
		}
	}
}

// activeModelScopesToKeep returns the scopes in wanted whose limit is still active.
func activeModelScopesToKeep(account *Account, wanted []string) map[string]bool {
	var keep map[string]bool
	for _, scope := range wanted {
		if account.isRateLimitActiveForKey(scope) {
			if keep == nil {
				keep = make(map[string]bool, len(wanted))
			}
			keep[scope] = true
		}
	}
	return keep
}

// hasRecoverableRuntimeStateExcept is hasRecoverableRuntimeState ignoring the
// model-level scopes in keep.
func hasRecoverableRuntimeStateExcept(account *Account, keep map[string]bool) bool {
	if len(keep) == 0 {
		return hasRecoverableRuntimeState(account)
	}
	if account == nil {
		return false
	}
	if account.RateLimitedAt != nil || account.RateLimitResetAt != nil || account.OverloadUntil != nil || account.TempUnschedulableUntil != nil {
		return true
	}
	if hasNonEmptyMapValue(account.Extra, "antigravity_quota_scopes") {
		return true
	}
	limits, _ := account.Extra[modelRateLimitsKey].(map[string]any)
	for scope := range limits {
		if !keep[scope] {
			return true
		}
	}
	return false
}
