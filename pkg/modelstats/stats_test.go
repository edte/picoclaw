package modelstats

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

func TestStoreRecordAndAsyncPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model_stats.json")
	store := NewStore(path, 20*time.Millisecond)

	store.Record("deepseek-flash", "deepseek", 120*time.Millisecond, &protocoltypes.UsageInfo{
		PromptTokens:          1000,
		CompletionTokens:      100,
		TotalTokens:           1100,
		PromptCacheHitTokens:  800,
		PromptCacheMissTokens: 200,
	}, nil)

	store.Record("gpt-6.2-sol", "codex", 300*time.Millisecond, &protocoltypes.UsageInfo{
		PromptTokens:     500,
		CompletionTokens: 50,
		TotalTokens:      550,
		CachedTokens:     250,
	}, nil)

	store.Record("gpt-6.2-sol", "codex", 50*time.Millisecond, nil, errors.New("timeout"))

	ds, ok := store.Get("deepseek-flash")
	if !ok {
		t.Fatal("expected deepseek-flash stats")
	}
	if ds.Requests != 1 || ds.Successes != 1 || ds.Failures != 0 {
		t.Fatalf("unexpected counts: %+v", ds)
	}
	if ds.CacheHitTokens != 800 || ds.CacheMissTokens != 200 || ds.CacheHitRatePct != 80 {
		t.Fatalf("unexpected deepseek cache stats: %+v", ds)
	}

	gpt, ok := store.Get("gpt-6.2-sol")
	if !ok {
		t.Fatal("expected gpt-6.2-sol stats")
	}
	if gpt.Requests != 2 || gpt.Successes != 1 || gpt.Failures != 1 {
		t.Fatalf("unexpected gpt counts: %+v", gpt)
	}
	if gpt.CacheHitTokens != 250 || gpt.CacheMissTokens != 250 || gpt.CacheHitRatePct != 50 {
		t.Fatalf("unexpected gpt cache stats: %+v", gpt)
	}

	// Wait for debounced async write, then close and reload into a new Store.
	time.Sleep(80 * time.Millisecond)
	store.Close()

	reloaded := NewStore(path, 20*time.Millisecond)
	defer reloaded.Close()

	ds2, ok := reloaded.Get("deepseek-flash")
	if !ok {
		t.Fatal("expected persisted deepseek-flash stats")
	}
	if ds2.CacheHitTokens != 800 || ds2.CacheHitRatePct != 80 {
		t.Fatalf("unexpected reloaded stats: %+v", ds2)
	}
}
