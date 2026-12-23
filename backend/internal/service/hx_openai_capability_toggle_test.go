package service

import (
	"context"
	"testing"
)

func TestHxOpenAICapabilityToggleDefaults(t *testing.T) {
	acc := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}
	if !acc.OpenAITextEnabled() || !acc.OpenAIImageEnabled() {
		t.Fatalf("missing extra must default both capabilities to enabled")
	}

	acc.Extra = map[string]any{
		hxOpenAITextEnabledExtraKey:  false,
		hxOpenAIImageEnabledExtraKey: true,
	}
	if acc.OpenAITextEnabled() {
		t.Fatalf("openai_text_enabled=false must disable text")
	}
	if !acc.OpenAIImageEnabled() {
		t.Fatalf("openai_image_enabled=true must keep image enabled")
	}
}

func TestHxOpenAICapabilityAllowsImageOnlyAccount(t *testing.T) {
	acc := &Account{
		Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Extra: map[string]any{
			hxOpenAITextEnabledExtraKey:  false,
			hxOpenAIImageEnabledExtraKey: true,
		},
	}
	ctx := context.Background()
	if hxOpenAICapabilityAllowsRequest(ctx, acc, "gpt-6.3-astra") {
		t.Fatalf("text request must be rejected for an image-only account")
	}
	if !hxOpenAICapabilityAllowsRequest(ctx, acc, "gpt-image-2.6-sunburst") {
		t.Fatalf("image model request must be allowed")
	}
	if !hxOpenAICapabilityAllowsRequest(WithOpenAIImageGenerationIntent(ctx), acc, "gpt-6.3-astra") {
		t.Fatalf("responses request with image_generation intent counts as image request")
	}
	if !hxOpenAICapabilityAllowsRequest(WithOpenAIImagesEndpoint(ctx), acc, "gpt-6.3-astra") {
		t.Fatalf("images endpoint request counts as image request")
	}
}

func TestHxOpenAICapabilityAllowsTextOnlyAccount(t *testing.T) {
	acc := &Account{
		Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Extra: map[string]any{
			hxOpenAITextEnabledExtraKey:  true,
			hxOpenAIImageEnabledExtraKey: false,
		},
	}
	ctx := context.Background()
	if !hxOpenAICapabilityAllowsRequest(ctx, acc, "gpt-6.3-astra") {
		t.Fatalf("text request must be allowed for a text-only account")
	}
	if hxOpenAICapabilityAllowsRequest(ctx, acc, "gpt-image-2.6-sunburst") {
		t.Fatalf("image request must be rejected for a text-only account")
	}
	if hxOpenAICapabilityAllowsRequest(WithOpenAIImageGenerationIntent(ctx), acc, "gpt-6.3-astra") {
		t.Fatalf("image intent request must be rejected for a text-only account")
	}
}

func TestHxOpenAICapabilityEligibilityReason(t *testing.T) {
	acc := &Account{
		ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Extra: map[string]any{hxOpenAITextEnabledExtraKey: false},
	}
	ctx := context.Background()
	reason := openAICompatibleAccountEligibilityFailureReasonBeforeProfit(ctx, acc, PlatformOpenAI, "gpt-6.3-astra", false, OpenAIEndpointCapabilityChatCompletions)
	if reason != "text_capability_disabled" {
		t.Fatalf("expected text_capability_disabled, got %q", reason)
	}
}

func TestHxOpenAICapabilityLeavesOtherPlatformsAlone(t *testing.T) {
	acc := &Account{
		Platform: PlatformAnthropic, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Extra: map[string]any{
			hxOpenAITextEnabledExtraKey:  false,
			hxOpenAIImageEnabledExtraKey: false,
		},
	}
	if !hxOpenAICapabilityAllowsRequest(context.Background(), acc, "claude-sonnet-4-5") {
		t.Fatalf("non-OpenAI accounts must not be affected by openai_* switches")
	}
}
