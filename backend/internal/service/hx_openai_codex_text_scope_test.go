//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// What a /responses request got on G1-PLUS at 12-10 10:42:57 when its 5h text
// window ran out. Upstream sub2api then rate-limited the whole account until
// 13:16, and no picture was drawn on it although its image window was free.
const codexTextUsageLimitBody = `{"error":{"eligible_promo":null,"limit_window_minutes":300,"message":"The usage limit has been reached","plan_type":"plus","resets_in_seconds":9200,"type":"usage_limit_reached"}}`

func codexText5hLimitHeaders() http.Header {
	headers := make(http.Header)
	headers.Set("x-codex-plan-type", "plus")
	headers.Set("x-codex-primary-used-percent", "100")
	headers.Set("x-codex-primary-window-minutes", "300")
	headers.Set("x-codex-primary-reset-after-seconds", "9200")
	headers.Set("x-codex-secondary-used-percent", "53")
	headers.Set("x-codex-secondary-window-minutes", "10080")
	headers.Set("x-codex-secondary-reset-after-seconds", "400000")
	return headers
}

func imagesRequestContext(model string) context.Context {
	return WithHxOpenAIImagesModel(WithOpenAIImagesEndpoint(WithOpenAIImageGenerationIntent(context.Background())), model)
}

func textQuotaFullAccount() *Account {
	return &Account{ID: 46, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Extra: map[string]any{
		"auto_pause_5h_threshold": 0.99,
		"codex_5h_used_percent":   100.0,
		"codex_5h_reset_at":       time.Now().Add(100 * time.Minute).Format(time.RFC3339),
		"codex_7d_used_percent":   53.0,
		"codex_7d_reset_at":       time.Now().Add(100 * time.Hour).Format(time.RFC3339),
		"codex_usage_updated_at":  time.Now().Format(time.RFC3339),
	}}
}

func TestShouldAutoPause_TextQuotaDoesNotPauseCodexImages(t *testing.T) {
	account := textQuotaFullAccount()

	paused, decision := shouldAutoPauseOpenAIAccountByQuota(context.Background(), account)
	require.True(t, paused, "text requests still stop at the 5h threshold")
	require.Equal(t, "5h", decision.window)

	paused, _ = shouldAutoPauseOpenAIAccountByQuota(imagesRequestContext("gpt-image-2.6-sunburst"), account)
	require.False(t, paused, "codex/images does not spend the 5h text window")

	// An image model that is not sent to codex/images is drawn through a text
	// model on /responses, which does spend the text window.
	paused, _ = shouldAutoPauseOpenAIAccountByQuota(imagesRequestContext("gpt-image-1"), account)
	require.True(t, paused)

	// The image model on a text endpoint (image_generation tool) is not exempt either.
	paused, _ = shouldAutoPauseOpenAIAccountByQuota(WithHxOpenAIImagesModel(context.Background(), "gpt-image-2.6-sunburst"), account)
	require.True(t, paused)
}

func TestShouldAutoPause_ImagesExemptionNeedsOAuth(t *testing.T) {
	account := textQuotaFullAccount()
	account.Type = AccountTypeAPIKey
	paused, _ := shouldAutoPauseOpenAIAccountByQuota(imagesRequestContext("gpt-image-2.6-sunburst"), account)
	require.True(t, paused)
}

func TestEligibility_TextQuotaFullAccountServesCodexImages(t *testing.T) {
	account := textQuotaFullAccount()
	reason := openAICompatibleAccountEligibilityFailureReasonBeforeProfit(context.Background(), account, PlatformOpenAI, "gpt-6-luna", false, "")
	require.Equal(t, "quota_auto_pause_5h", reason)
	reason = openAICompatibleAccountEligibilityFailureReasonBeforeProfit(imagesRequestContext("gpt-image-2.6-sunburst"), account, PlatformOpenAI, "gpt-image-2.6-sunburst", false, "")
	require.Empty(t, reason)
}

func TestCodexTextScope_OnlyTextRequestsCheckIt(t *testing.T) {
	account := accountWithModelLimits(46, map[string]time.Time{hxCodexTextRateLimitKey: time.Now().Add(time.Hour)})
	account.Schedulable = true

	require.False(t, account.IsSchedulableForModelWithContext(context.Background(), "gpt-6-luna"))
	require.False(t, account.IsSchedulableForModelWithContext(imagesRequestContext("gpt-image-1"), "gpt-image-1"))
	require.True(t, account.IsSchedulableForModelWithContext(imagesRequestContext("gpt-image-2.6-sunburst"), "gpt-image-2.6-sunburst"))

	// API-key accounts have no Codex windows and never carry the scope.
	apiKey := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.NotContains(t, apiKey.modelRateLimitKeysForRequest(context.Background(), "gpt-6-luna"), hxCodexTextRateLimitKey)
}

func TestCodexImagesStillStopOnTheImageScope(t *testing.T) {
	account := accountWithModelLimits(32, map[string]time.Time{openAIImageGenerationRateLimitKey: time.Now().Add(time.Hour)})
	account.Schedulable = true
	require.False(t, account.IsSchedulableForModelWithContext(imagesRequestContext("gpt-image-2.6-sunburst"), "gpt-image-2.6-sunburst"))
	require.True(t, account.IsSchedulableForModelWithContext(context.Background(), "gpt-6-luna"))
}

func TestHandleOpenAIAccountUpstreamError_CodexTextQuota429OnlyLimitsText(t *testing.T) {
	repo := &imageQuotaAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := &Account{ID: 46, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	before := time.Now()
	disabled := svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusTooManyRequests, codexText5hLimitHeaders(), []byte(codexTextUsageLimitBody), "gpt-6.2-sol")

	require.False(t, disabled)
	require.Zero(t, repo.rateLimitedCalls, "the whole account must not be rate limited")
	_, blocked := svc.openaiAccountRuntimeBlockUntil.Load(account.ID)
	require.False(t, blocked, "the whole account must not be blocked in memory")
	require.Len(t, repo.modelRateLimitCalls, 1)
	call := repo.modelRateLimitCalls[0]
	require.Equal(t, hxCodexTextRateLimitKey, call.scope)
	require.Equal(t, hxCodexTextRateLimitReason, call.reason)
	require.WithinDuration(t, before.Add(9200*time.Second), call.resetAt, 5*time.Second)
}

func TestHandleOpenAIAccountUpstreamError_BodyOnlyTextQuota429(t *testing.T) {
	repo := &imageQuotaAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := &Account{ID: 46, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{}, []byte(codexTextUsageLimitBody), "gpt-6.2-sol")

	require.Zero(t, repo.rateLimitedCalls)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, hxCodexTextRateLimitKey, repo.modelRateLimitCalls[0].scope)
}

func TestHandleOpenAIAccountUpstreamError_OtherOAuth429KeepsUpstreamHandling(t *testing.T) {
	repo := &imageQuotaAccountRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
	account := &Account{ID: 46, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	headers := make(http.Header)
	headers.Set("x-codex-primary-used-percent", "100")
	headers.Set("x-codex-primary-window-minutes", "300")
	headers.Set("x-codex-primary-reset-after-seconds", "600")
	headers.Set("x-codex-secondary-used-percent", "40")
	headers.Set("x-codex-secondary-window-minutes", "10080")

	// A spark shadow keeps its own handling.
	shadowParent := int64(9)
	shadow := &Account{ID: 47, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &shadowParent}
	if shadow.IsShadow() {
		require.False(t, svc.rateLimitService.HandleOpenAICodexTextQuota429(context.Background(), shadow, headers, []byte(codexTextUsageLimitBody)))
	}

	// A 429 that is not a used-up allowance is left to upstream sub2api.
	require.False(t, svc.rateLimitService.HandleOpenAICodexTextQuota429(context.Background(), account, http.Header{}, []byte(`{"error":{"type":"rate_limit_exceeded","message":"slow down"}}`)))
	// The image window's 429 outside codex/images keeps the upstream path too.
	require.False(t, svc.rateLimitService.HandleOpenAICodexTextQuota429(context.Background(), account, codexImageUsageLimitHeaders(), []byte(codexImageUsageLimitBody)))
	// API-key accounts keep upstream handling.
	apiKey := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.False(t, svc.rateLimitService.HandleOpenAICodexTextQuota429(context.Background(), apiKey, codexText5hLimitHeaders(), []byte(codexTextUsageLimitBody)))
}

func TestAccountTest429_StaysOnItsAllowance(t *testing.T) {
	repo := &imageQuotaAccountRepoStub{}
	svc := &AccountTestService{accountRepo: repo}

	text := &Account{ID: 46, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	svc.reconcileOpenAI429State(context.Background(), text, codexText5hLimitHeaders(), []byte(codexTextUsageLimitBody))
	require.Zero(t, repo.rateLimitedCalls)
	require.Nil(t, text.RateLimitResetAt)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, hxCodexTextRateLimitKey, repo.modelRateLimitCalls[0].scope)

	image := &Account{ID: 32, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	svc.reconcileOpenAI429State(context.Background(), image, codexImageUsageLimitHeaders(), []byte(codexImageUsageLimitBody))
	require.Zero(t, repo.rateLimitedCalls)
	require.Len(t, repo.modelRateLimitCalls, 2)
	require.Equal(t, openAIImageGenerationRateLimitKey, repo.modelRateLimitCalls[1].scope)

	// Anything else keeps the upstream account-wide limit.
	other := &Account{ID: 33, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	headers := make(http.Header)
	headers.Set("retry-after", "30")
	svc.reconcileOpenAI429State(context.Background(), other, headers, []byte(`{"error":{"type":"rate_limit_exceeded","message":"slow down","resets_in_seconds":30}}`))
	require.Equal(t, 1, repo.rateLimitedCalls)
}

func TestRecoverAfterImageModelTest_KeepsActiveTextLimit(t *testing.T) {
	account := accountWithModelLimits(46, map[string]time.Time{hxCodexTextRateLimitKey: time.Now().Add(time.Hour)})
	repo := &imageScopeClearRepoStub{}
	repo.getByIDAccount = account
	svc := &RateLimitService{accountRepo: repo}

	_, err := svc.RecoverAccountAfterSuccessfulModelTest(context.Background(), 46, "gpt-image-2.6-sunburst")
	require.NoError(t, err)
	require.Zero(t, repo.clearModelRateLimitCalls, "nothing else to clear, so the text limit is left alone")
	require.Empty(t, repo.restoredScopes)
}

func TestRecoverAfterTextModelTest_ClearsTextLimit(t *testing.T) {
	account := accountWithModelLimits(46, map[string]time.Time{hxCodexTextRateLimitKey: time.Now().Add(time.Hour)})
	repo := &imageScopeClearRepoStub{}
	repo.getByIDAccount = account
	svc := &RateLimitService{accountRepo: repo}

	_, err := svc.RecoverAccountAfterSuccessfulModelTest(context.Background(), 46, "gpt-6-luna")
	require.NoError(t, err)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Empty(t, repo.restoredScopes)
}
