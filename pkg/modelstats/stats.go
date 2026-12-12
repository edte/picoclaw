package modelstats

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

const defaultFlushDebounce = 2 * time.Second

// ModelStats tracks cumulative usage, cache hit rate, and latency for one model.
type ModelStats struct {
	ModelName        string  `json:"model_name"`
	Provider         string  `json:"provider,omitempty"`
	Requests         int64   `json:"requests"`
	Successes        int64   `json:"successes"`
	Failures         int64   `json:"failures"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	CacheHitTokens   int64   `json:"cache_hit_tokens"`
	CacheMissTokens  int64   `json:"cache_miss_tokens"`
	CacheHitRatePct  float64 `json:"cache_hit_rate_pct"`
	TotalLatencyMs   int64   `json:"total_latency_ms"`
	AvgLatencyMs     int64   `json:"avg_latency_ms"`
	LastLatencyMs    int64   `json:"last_latency_ms"`
	LastUsedAt       string  `json:"last_used_at,omitempty"`
	LastError        string  `json:"last_error,omitempty"`
	LastErrorAt      string  `json:"last_error_at,omitempty"`
}

type persistedFile struct {
	UpdatedAt string                 `json:"updated_at"`
	Models    map[string]*ModelStats `json:"models"`
}

// Store keeps per-model statistics in memory and persists them asynchronously.
type Store struct {
	mu            sync.RWMutex
	path          string
	models        map[string]*ModelStats
	dirty         bool
	flushDebounce time.Duration
	notifyCh      chan struct{}
	workerOnce    sync.Once
	stopCh        chan struct{}
	doneCh        chan struct{}
}

var (
	defaultMu    sync.RWMutex
	defaultStore = NewStore("", defaultFlushDebounce)
)

// NewStore creates a Store that persists to path (empty string disables disk persistence).
func NewStore(path string, debounce time.Duration) *Store {
	if debounce <= 0 {
		debounce = defaultFlushDebounce
	}
	s := &Store{
		path:          strings.TrimSpace(path),
		models:        make(map[string]*ModelStats),
		flushDebounce: debounce,
		notifyCh:      make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
	if s.path != "" {
		s.load()
		s.startWorker()
	}
	return s
}

// Default returns the process-wide default Store.
func Default() *Store {
	defaultMu.RLock()
	s := defaultStore
	defaultMu.RUnlock()
	return s
}

// InitDefault initializes the process-wide default Store at the given file path.
func InitDefault(path string) *Store {
	path = strings.TrimSpace(path)
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultStore != nil && defaultStore.path == path && path != "" {
		return defaultStore
	}
	if defaultStore != nil && defaultStore.path != "" {
		defaultStore.Close()
	}
	defaultStore = NewStore(path, defaultFlushDebounce)
	return defaultStore
}

// Record updates statistics for modelName and schedules an asynchronous disk flush.
func (s *Store) Record(
	modelName, provider string,
	latency time.Duration,
	usage *protocoltypes.UsageInfo,
	callErr error,
) {
	if s == nil {
		return
	}
	key := strings.TrimSpace(modelName)
	if key == "" {
		key = strings.TrimSpace(provider)
	}
	if key == "" {
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	latencyMs := latency.Milliseconds()
	if latencyMs < 0 {
		latencyMs = 0
	}

	s.mu.Lock()
	entry, ok := s.models[key]
	if !ok {
		entry = &ModelStats{ModelName: key}
		s.models[key] = entry
	}
	if p := strings.TrimSpace(provider); p != "" {
		entry.Provider = p
	}
	entry.Requests++
	entry.TotalLatencyMs += latencyMs
	entry.LastLatencyMs = latencyMs
	entry.LastUsedAt = now

	if callErr != nil {
		entry.Failures++
		entry.LastError = callErr.Error()
		entry.LastErrorAt = now
	} else {
		entry.Successes++
	}

	if usage != nil {
		entry.PromptTokens += int64(usage.PromptTokens)
		entry.CompletionTokens += int64(usage.CompletionTokens)
		entry.TotalTokens += int64(usage.TotalTokens)

		hit := int64(usage.EffectiveCacheHitTokens())
		miss := int64(usage.PromptCacheMissTokens)
		if miss == 0 && int64(usage.PromptTokens) >= hit {
			miss = int64(usage.PromptTokens) - hit
		}
		entry.CacheHitTokens += hit
		entry.CacheMissTokens += miss
	}
	finalizeDerived(entry)
	s.dirty = true
	s.mu.Unlock()

	s.scheduleFlush()
}

// Snapshot returns a deep copy of all recorded model stats.
func (s *Store) Snapshot() map[string]ModelStats {
	if s == nil {
		return map[string]ModelStats{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make(map[string]ModelStats, len(s.models))
	for k, v := range s.models {
		if v == nil {
			continue
		}
		copyVal := *v
		finalizeDerived(&copyVal)
		out[k] = copyVal
	}
	return out
}

// Get returns a copy of stats for a specific model name.
func (s *Store) Get(modelName string) (ModelStats, bool) {
	if s == nil {
		return ModelStats{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	v, ok := s.models[strings.TrimSpace(modelName)]
	if !ok || v == nil {
		return ModelStats{}, false
	}
	copyVal := *v
	finalizeDerived(&copyVal)
	return copyVal, true
}

// Flush immediately persists pending changes to disk if a path is configured.
func (s *Store) Flush() error {
	if s == nil || s.path == "" {
		return nil
	}

	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	snapshot := make(map[string]*ModelStats, len(s.models))
	for k, v := range s.models {
		if v == nil {
			continue
		}
		copyVal := *v
		finalizeDerived(&copyVal)
		snapshot[k] = &copyVal
	}
	s.dirty = false
	s.mu.Unlock()

	payload := persistedFile{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Models:    snapshot,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Close flushes pending updates and stops the background writer.
func (s *Store) Close() {
	if s == nil || s.path == "" {
		return
	}
	select {
	case <-s.stopCh:
		return
	default:
		close(s.stopCh)
	}
	<-s.doneCh
}

func (s *Store) startWorker() {
	s.workerOnce.Do(func() {
		go func() {
			defer close(s.doneCh)
			var timer *time.Timer
			var timerC <-chan time.Time

			for {
				select {
				case <-s.notifyCh:
					if timer == nil {
						timer = time.NewTimer(s.flushDebounce)
						timerC = timer.C
					} else {
						if !timer.Stop() {
							select {
							case <-timer.C:
							default:
							}
						}
						timer.Reset(s.flushDebounce)
					}
				case <-timerC:
					timer = nil
					timerC = nil
					if err := s.Flush(); err != nil {
						logger.WarnCF("modelstats", "Failed to persist model stats", map[string]any{
							"path":  s.path,
							"error": err.Error(),
						})
					}
				case <-s.stopCh:
					if timer != nil {
						timer.Stop()
					}
					if err := s.Flush(); err != nil {
						logger.WarnCF("modelstats", "Failed to flush model stats on close", map[string]any{
							"path":  s.path,
							"error": err.Error(),
						})
					}
					return
				}
			}
		}()
	})
}

func (s *Store) scheduleFlush() {
	if s.path == "" {
		return
	}
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *Store) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.WarnCF("modelstats", "Failed to read persisted model stats", map[string]any{
				"path":  s.path,
				"error": err.Error(),
			})
		}
		return
	}
	var parsed persistedFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		logger.WarnCF("modelstats", "Failed to decode persisted model stats", map[string]any{
			"path":  s.path,
			"error": err.Error(),
		})
		return
	}
	if parsed.Models != nil {
		for k, v := range parsed.Models {
			if v == nil {
				continue
			}
			finalizeDerived(v)
			s.models[k] = v
		}
	}
}

func finalizeDerived(m *ModelStats) {
	if m == nil {
		return
	}
	if m.Requests > 0 {
		m.AvgLatencyMs = m.TotalLatencyMs / m.Requests
	}
	denom := m.CacheHitTokens + m.CacheMissTokens
	if denom > 0 {
		rate := float64(m.CacheHitTokens) * 100 / float64(denom)
		m.CacheHitRatePct = math.Round(rate*100) / 100
	} else {
		m.CacheHitRatePct = 0
	}
}
