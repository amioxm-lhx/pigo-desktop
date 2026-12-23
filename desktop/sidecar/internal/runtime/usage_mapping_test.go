package runtime

import (
	"testing"

	"github.com/smallnest/pigo/internal/agentcore"
)

// TestToMessageUsageConvertsToUncachedInput pins the renderer's usage contract:
// protocol.MessageUsage.InputTokens is the uncached prompt portion while
// TotalTokens stays the absolute prompt + output total.
func TestToMessageUsageConvertsToUncachedInput(t *testing.T) {
	// OpenAI: prompt_tokens already includes prompt_tokens_details.cached_tokens.
	openai := toMessageUsage(&agentcore.Usage{InputTokens: 100, OutputTokens: 7, CacheReadTokens: 80})
	if openai.InputTokens != 20 || openai.CacheReadTokens != 80 || openai.TotalTokens != 107 {
		t.Fatalf("openai usage = %+v, want input=20 cacheRead=80 total=107", *openai)
	}

	// Anthropic: 462 = 12 uncached + 400 cache read + 50 cache write.
	anthropic := toMessageUsage(&agentcore.Usage{
		InputTokens: 462, OutputTokens: 9, CacheReadTokens: 400, CacheWriteTokens: 50,
	})
	if anthropic.InputTokens != 12 || anthropic.CacheWriteTokens != 50 || anthropic.TotalTokens != 471 {
		t.Fatalf("anthropic usage = %+v, want input=12 cacheWrite=50 total=471", *anthropic)
	}

	// The renderer divides cacheRead by (uncached + cacheRead), so 80 cached of a
	// 100-token prompt must stay 80% instead of the 44% a raw pass-through gives.
	if rate := 100 * openai.CacheReadTokens / (openai.InputTokens + openai.CacheReadTokens); rate != 80 {
		t.Fatalf("hit rate = %d%%, want 80%%", rate)
	}
}

// TestToMessageUsageWithoutCacheIsUnchanged guards the providers that report no
// cache at all: the mapping must stay a straight copy.
func TestToMessageUsageWithoutCacheIsUnchanged(t *testing.T) {
	got := toMessageUsage(&agentcore.Usage{InputTokens: 100, OutputTokens: 7})
	if got.InputTokens != 100 || got.CacheReadTokens != 0 || got.TotalTokens != 107 {
		t.Fatalf("usage = %+v, want input=100 cacheRead=0 total=107", *got)
	}
	if toMessageUsage(nil) != nil {
		t.Fatal("nil usage must map to nil")
	}
}

// TestToMessageUsageClampsNegativeUncached covers a gateway that reports cache
// counts outside InputTokens: the exposed portion clamps at zero but the total
// still reflects what the provider reported.
func TestToMessageUsageClampsNegativeUncached(t *testing.T) {
	got := toMessageUsage(&agentcore.Usage{InputTokens: 10, OutputTokens: 1, CacheReadTokens: 40})
	if got.InputTokens != 0 || got.TotalTokens != 11 {
		t.Fatalf("usage = %+v, want input=0 total=11", *got)
	}
}
