package service

// hx patch: per-account "text / image" capability switches.
//
// accounts.extra:
//
//	openai_text_enabled: false  -> this OpenAI account is never scheduled for text requests
//	openai_image_enabled: false -> this OpenAI account is never scheduled for image-generation requests
//
// A missing (or non-bool) value means enabled, so existing accounts keep both
// capabilities. The switches are independent of quota / rate limits: they let an
// account with remaining quota be dedicated to image requests only (or text only).

import (
	"context"
)

const (
	hxOpenAITextEnabledExtraKey  = "openai_text_enabled"
	hxOpenAIImageEnabledExtraKey = "openai_image_enabled"
)

func hxExtraBool(extra map[string]any, key string) (bool, bool) {
	if extra == nil {
		return false, false
	}
	raw, ok := extra[key]
	if !ok {
		return false, false
	}
	value, ok := raw.(bool)
	return value, ok
}

// OpenAITextEnabled reports whether this account may serve text requests.
func (a *Account) OpenAITextEnabled() bool {
	if a == nil {
		return false
	}
	if value, ok := hxExtraBool(a.Extra, hxOpenAITextEnabledExtraKey); ok {
		return value
	}
	return true
}

// OpenAIImageEnabled reports whether this account may serve image-generation requests.
func (a *Account) OpenAIImageEnabled() bool {
	if a == nil {
		return false
	}
	if value, ok := hxExtraBool(a.Extra, hxOpenAIImageEnabledExtraKey); ok {
		return value
	}
	return true
}

// hxOpenAIImageIntentRequest reports whether the request is an image-generation
// request: an image model on /v1/images/*, or an explicit image-generation
// intent on /v1/responses (image_generation tool / Codex image bridge).
func hxOpenAIImageIntentRequest(ctx context.Context, requestedModel string) bool {
	if isOpenAIImageGenerationModel(requestedModel) {
		return true
	}
	if OpenAIImageGenerationIntentFromContext(ctx) || OpenAIImagesEndpointFromContext(ctx) {
		return true
	}
	if model := hxOpenAIImagesModelFromContext(ctx); model != "" && isOpenAIImageGenerationModel(model) {
		return true
	}
	return false
}

// hxOpenAICapabilityAllowsRequest applies the account's text/image switches.
// Only OpenAI accounts use the switches; every other platform is unaffected.
func hxOpenAICapabilityAllowsRequest(ctx context.Context, account *Account, requestedModel string) bool {
	if account == nil || !account.IsOpenAI() {
		return true
	}
	if hxOpenAIImageIntentRequest(ctx, requestedModel) {
		return account.OpenAIImageEnabled()
	}
	return account.OpenAITextEnabled()
}
