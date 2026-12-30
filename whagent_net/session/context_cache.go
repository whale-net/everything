package session

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"

	"github.com/google/uuid"
)

// Default cache bounds pinned by Q-CTX-2.
const (
	DefaultContextCacheMaxRecords = 10000
	DefaultContextCacheMaxBytes   = 67108864 // 64 MiB
)

// Environment variable names for cache bounds.
const (
	EnvContextCacheMaxRecords = "WHAGENT_CONTEXT_CACHE_MAX_RECORDS"
	EnvContextCacheMaxBytes   = "WHAGENT_CONTEXT_CACHE_MAX_BYTES"
	EnvContextChainMaxHops    = "WHAGENT_CONTEXT_CHAIN_MAX_HOPS"
	EnvContextChainMaxBytes   = "WHAGENT_CONTEXT_CHAIN_MAX_BYTES"
)

// ContextCacheConfig bounds the in-process context record cache.
type ContextCacheConfig struct {
	MaxRecords    int
	MaxBytes      int64
	ChainMaxHops  int
	ChainMaxBytes int64
}

// DefaultContextCacheConfig returns the pinned default cache configuration.
func DefaultContextCacheConfig() ContextCacheConfig {
	return ContextCacheConfig{
		MaxRecords:    DefaultContextCacheMaxRecords,
		MaxBytes:      DefaultContextCacheMaxBytes,
		ChainMaxHops:  DefaultMaxChainHops,
		ChainMaxBytes: DefaultMaxChainBytes,
	}
}

// LoadContextCacheConfigFromEnv parses WHAGENT_CONTEXT_* overrides on top of
// DefaultContextCacheConfig and validates the resulting bounds.
func LoadContextCacheConfigFromEnv() (ContextCacheConfig, error) {
	cfg := DefaultContextCacheConfig()
	if v := os.Getenv(EnvContextCacheMaxRecords); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s must be a positive integer, got %q", EnvContextCacheMaxRecords, v)
		}
		cfg.MaxRecords = n
	}
	if v := os.Getenv(EnvContextCacheMaxBytes); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s must be a positive integer, got %q", EnvContextCacheMaxBytes, v)
		}
		cfg.MaxBytes = n
	}
	if v := os.Getenv(EnvContextChainMaxHops); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s must be a positive integer, got %q", EnvContextChainMaxHops, v)
		}
		cfg.ChainMaxHops = n
	}
	if v := os.Getenv(EnvContextChainMaxBytes); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("%s must be a positive integer, got %q", EnvContextChainMaxBytes, v)
		}
		cfg.ChainMaxBytes = n
	}
	return cfg, nil
}

// ChainLimits returns the chain traversal bounds from the config.
func (c ContextCacheConfig) ChainLimits() ChainLimits {
	return ChainLimits{MaxHops: c.ChainMaxHops, MaxBytes: c.ChainMaxBytes}
}

// ContextCacheStats is a snapshot of cache hit/miss/eviction counters.
type ContextCacheStats struct {
	Hits            uint64
	Misses          uint64
	Evictions       uint64
	OversizedBypass uint64
}

type contextCacheEntry struct {
	id  uuid.UUID
	rec ContextRecord
}

// ContextCache is a thread-safe bounded LRU over immutable ContextRecords,
// tracking both record count and payload bytes.
type ContextCache struct {
	cfg ContextCacheConfig

	mu            sync.Mutex
	order         *list.List // front = most recently used
	entries       map[uuid.UUID]*list.Element
	bytes         int64
	hits          uint64
	misses        uint64
	evictions     uint64
	oversizedSkip uint64
}

// NewContextCache constructs a bounded cache with the given configuration.
func NewContextCache(cfg ContextCacheConfig) *ContextCache {
	if cfg.MaxRecords <= 0 {
		cfg.MaxRecords = DefaultContextCacheMaxRecords
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultContextCacheMaxBytes
	}
	return &ContextCache{
		cfg:     cfg,
		order:   list.New(),
		entries: make(map[uuid.UUID]*list.Element),
	}
}

func contextRecordSize(rec ContextRecord) int64 {
	if rec.ByteSize > 0 {
		return rec.ByteSize
	}
	return int64(len(rec.Payload))
}

// Get returns the cached record for id, if present.
func (c *ContextCache) Get(id uuid.UUID) (ContextRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[id]
	if !ok {
		c.misses++
		return ContextRecord{}, false
	}
	c.order.MoveToFront(elem)
	c.hits++
	return elem.Value.(*contextCacheEntry).rec, true
}

// Put inserts rec, evicting least-recently-used entries to fit both count and
// byte bounds. Records larger than MaxBytes are skipped.
func (c *ContextCache) Put(rec ContextRecord) {
	size := contextRecordSize(rec)
	if size > c.cfg.MaxBytes {
		c.mu.Lock()
		c.oversizedSkip++
		c.mu.Unlock()
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.entries[rec.ID]; ok {
		entry := elem.Value.(*contextCacheEntry)
		c.bytes -= contextRecordSize(entry.rec)
		entry.rec = rec
		c.bytes += size
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(&contextCacheEntry{id: rec.ID, rec: rec})
		c.entries[rec.ID] = elem
		c.bytes += size
	}

	for c.order.Len() > c.cfg.MaxRecords || c.bytes > c.cfg.MaxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		entry := back.Value.(*contextCacheEntry)
		c.order.Remove(back)
		delete(c.entries, entry.id)
		c.bytes -= contextRecordSize(entry.rec)
		c.evictions++
	}
}

// Stats returns a snapshot of the cache counters.
func (c *ContextCache) Stats() ContextCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ContextCacheStats{
		Hits:            c.hits,
		Misses:          c.misses,
		Evictions:       c.evictions,
		OversizedBypass: c.oversizedSkip,
	}
}

// CachingContextStore wraps a ContextStore with an in-process ContextCache.
type CachingContextStore struct {
	backing ContextStore
	cache   *ContextCache
}

var _ ContextStore = (*CachingContextStore)(nil)

// NewCachingContextStore wraps backing with cache.
func NewCachingContextStore(backing ContextStore, cache *ContextCache) *CachingContextStore {
	return &CachingContextStore{backing: backing, cache: cache}
}

// Cache returns the underlying cache, e.g. for reading stats.
func (s *CachingContextStore) Cache() *ContextCache {
	return s.cache
}

// PutRecord writes through to the backing store and populates the cache.
func (s *CachingContextStore) PutRecord(ctx context.Context, in PutContextRecordInput) (ContextRecord, error) {
	rec, err := s.backing.PutRecord(ctx, in)
	if err != nil {
		return ContextRecord{}, err
	}
	s.cache.Put(rec)
	return rec, nil
}

// GetRecordsByIDs serves cache hits locally and fetches only misses from the
// backing store, preserving first-seen order and deduplication.
func (s *CachingContextStore) GetRecordsByIDs(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error) {
	if len(ids) == 0 {
		return []ContextRecord{}, nil
	}

	seen := make(map[uuid.UUID]bool, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}

	byID := make(map[uuid.UUID]ContextRecord, len(unique))
	var misses []uuid.UUID
	for _, id := range unique {
		if rec, ok := s.cache.Get(id); ok {
			byID[id] = rec
		} else {
			misses = append(misses, id)
		}
	}

	if len(misses) > 0 {
		fetched, err := s.backing.GetRecordsByIDs(ctx, sessionID, misses)
		if err != nil {
			return nil, err
		}
		for _, rec := range fetched {
			byID[rec.ID] = rec
			s.cache.Put(rec)
		}
	}

	out := make([]ContextRecord, 0, len(unique))
	for _, id := range unique {
		rec, ok := byID[id]
		if !ok {
			return nil, &ErrContextNotFound{MissingIDs: []uuid.UUID{id}}
		}
		out = append(out, rec)
	}
	return out, nil
}

// ResolveHeadChain consults the cache on each hop before hitting the backing
// store.
func (s *CachingContextStore) ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, limits ChainLimits) ([]ContextRecord, error) {
	if sessionID == uuid.Nil || headID == uuid.Nil {
		return nil, errors.New("resolve head chain: session_id and head_id are required")
	}

	visited := make(map[uuid.UUID]bool)
	var chain []ContextRecord
	var totalBytes int64
	hops := 0
	current := headID

	for {
		if visited[current] {
			return nil, fmt.Errorf("%w: %s", ErrContextCycle, current)
		}
		visited[current] = true

		rec, err := s.loadOne(ctx, sessionID, current)
		if err != nil {
			return nil, err
		}

		chain = append(chain, rec)
		totalBytes += rec.ByteSize
		if limits.MaxBytes > 0 && totalBytes > limits.MaxBytes {
			return nil, fmt.Errorf("%w: byte limit %d exceeded at record %s", ErrContextChainLimitExceeded, limits.MaxBytes, rec.ID)
		}

		if rec.ParentHeadID == nil {
			break
		}
		if limits.MaxHops > 0 && hops >= limits.MaxHops {
			return nil, fmt.Errorf("%w: hop limit %d exceeded at record %s", ErrContextChainLimitExceeded, limits.MaxHops, rec.ID)
		}
		hops++
		current = *rec.ParentHeadID
	}

	// Reverse to oldest-first so callers read the context in creation order.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}

func (s *CachingContextStore) loadOne(ctx context.Context, sessionID, id uuid.UUID) (ContextRecord, error) {
	if rec, ok := s.cache.Get(id); ok {
		return rec, nil
	}
	fetched, err := s.backing.GetRecordsByIDs(ctx, sessionID, []uuid.UUID{id})
	if err != nil {
		var notFound *ErrContextNotFound
		if errors.As(err, &notFound) {
			return ContextRecord{}, fmt.Errorf("%w: %s", ErrContextMissingLink, id)
		}
		return ContextRecord{}, fmt.Errorf("resolve head chain: load %s: %w", id, err)
	}
	if len(fetched) == 0 {
		return ContextRecord{}, fmt.Errorf("%w: %s", ErrContextMissingLink, id)
	}
	rec := fetched[0]
	s.cache.Put(rec)
	return rec, nil
}

// ArchiveSessionRecords delegates archival to the backing store.
func (s *CachingContextStore) ArchiveSessionRecords(ctx context.Context, sessionID uuid.UUID) error {
	return s.backing.ArchiveSessionRecords(ctx, sessionID)
}
