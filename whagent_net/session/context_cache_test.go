package session

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contextCacheFakeStore is an in-memory ContextStore recording how often the
// durable read paths were touched.
type contextCacheFakeStore struct {
	mu           sync.Mutex
	records      map[uuid.UUID]ContextRecord
	getCalls     int64
	resolveCalls int64
}

func newContextCacheFakeStore(recs ...ContextRecord) *contextCacheFakeStore {
	s := &contextCacheFakeStore{records: make(map[uuid.UUID]ContextRecord, len(recs))}
	for _, rec := range recs {
		s.records[rec.ID] = rec
	}
	return s
}

func (s *contextCacheFakeStore) PutRecord(_ context.Context, in PutContextRecordInput) (ContextRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := ContextRecord{
		ID:             uuid.New(),
		SessionID:      in.SessionID,
		Kind:           in.Kind,
		ParentHeadID:   in.ParentHeadID,
		ExplicitRefIDs: in.ExplicitRefIDs,
		Payload:        in.Payload,
		ByteSize:       int64(len(in.Payload)),
	}
	s.records[rec.ID] = rec
	return rec, nil
}

func (s *contextCacheFakeStore) GetRecordsByIDs(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error) {
	atomic.AddInt64(&s.getCalls, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ContextRecord, 0, len(ids))
	var missing []uuid.UUID
	for _, id := range ids {
		rec, ok := s.records[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		out = append(out, rec)
	}
	if len(missing) > 0 {
		return nil, &ErrContextNotFound{MissingIDs: missing}
	}
	return out, nil
}

func (s *contextCacheFakeStore) ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, _ ChainLimits) ([]ContextRecord, error) {
	atomic.AddInt64(&s.resolveCalls, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	var chain []ContextRecord
	seen := make(map[uuid.UUID]bool)
	current := headID
	for {
		if seen[current] {
			break
		}
		seen[current] = true
		rec, ok := s.records[current]
		if !ok {
			return nil, ErrContextMissingLink
		}
		chain = append(chain, rec)
		if rec.ParentHeadID == nil {
			break
		}
		current = *rec.ParentHeadID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}

func (s *contextCacheFakeStore) ArchiveSessionRecords(context.Context, uuid.UUID) error { return nil }

func (s *contextCacheFakeStore) getCallCount() int64 {
	return atomic.LoadInt64(&s.getCalls)
}

func contextCacheFakeRecord(payloadSize int) ContextRecord {
	payload := make([]byte, payloadSize)
	payload[0] = 'x'
	return ContextRecord{
		ID:       uuid.New(),
		Kind:     "summary",
		Payload:  payload,
		ByteSize: int64(payloadSize),
	}
}

func TestContextCacheCountEviction(t *testing.T) {
	cfg := DefaultContextCacheConfig()
	cfg.MaxRecords = 2
	cfg.MaxBytes = 1 << 20
	cache := NewContextCache(cfg)

	a, b, c := contextCacheFakeRecord(1), contextCacheFakeRecord(1), contextCacheFakeRecord(1)
	cache.Put(a)
	cache.Put(b)

	// Touch a so b becomes the least-recently-used entry.
	_, ok := cache.Get(a.ID)
	require.True(t, ok)

	cache.Put(c)

	_, ok = cache.Get(b.ID)
	assert.False(t, ok, "b should have been evicted")
	_, okA := cache.Get(a.ID)
	_, okC := cache.Get(c.ID)
	assert.True(t, okA, "a should remain after LRU touch")
	assert.True(t, okC, "c should be present")
	assert.Equal(t, uint64(1), cache.Stats().Evictions)
}

func TestContextCacheByteEviction(t *testing.T) {
	cfg := DefaultContextCacheConfig()
	cfg.MaxRecords = 100
	cfg.MaxBytes = 10
	cache := NewContextCache(cfg)

	a := contextCacheFakeRecord(6)
	b := contextCacheFakeRecord(6)
	cache.Put(a)
	cache.Put(b)

	_, okA := cache.Get(a.ID)
	_, okB := cache.Get(b.ID)
	assert.False(t, okA, "a should be evicted once bytes exceed the cap")
	assert.True(t, okB, "b should be present")
	assert.Equal(t, uint64(1), cache.Stats().Evictions)
}

func TestContextCacheOversizedRecordBypass(t *testing.T) {
	cfg := DefaultContextCacheConfig()
	cfg.MaxRecords = 100
	cfg.MaxBytes = 10
	cache := NewContextCache(cfg)

	normal := contextCacheFakeRecord(4)
	cache.Put(normal)

	oversized := contextCacheFakeRecord(11)
	cache.Put(oversized)

	stats := cache.Stats()
	assert.Equal(t, uint64(1), stats.OversizedBypass)
	assert.Equal(t, uint64(0), stats.Evictions, "oversized bypass must not evict resident entries")

	_, okNormal := cache.Get(normal.ID)
	_, okOversized := cache.Get(oversized.ID)
	assert.True(t, okNormal, "resident entry must survive an oversized bypass")
	assert.False(t, okOversized, "oversized record must not be cached")
}

func TestContextCacheConcurrentAccess(t *testing.T) {
	cfg := DefaultContextCacheConfig()
	cfg.MaxRecords = 16
	cfg.MaxBytes = 1 << 16
	cache := NewContextCache(cfg)

	records := make([]ContextRecord, 0, 64)
	for i := 0; i < 64; i++ {
		records = append(records, contextCacheFakeRecord(1))
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				rec := records[(offset+j)%len(records)]
				cache.Put(rec)
				cache.Get(rec.ID)
				_ = cache.Stats()
			}
		}(i)
	}
	wg.Wait()

	cache.mu.Lock()
	defer cache.mu.Unlock()
	assert.Equal(t, 16, cache.order.Len())
}

func TestCachingStoreWarmBulkReadPreservesOrderAndDedup(t *testing.T) {
	sessionID := uuid.New()
	a, b, c := contextCacheFakeRecord(2), contextCacheFakeRecord(2), contextCacheFakeRecord(2)
	a.SessionID, b.SessionID, c.SessionID = sessionID, sessionID, sessionID
	backing := newContextCacheFakeStore(a, b, c)
	store := NewCachingContextStore(backing, NewContextCache(DefaultContextCacheConfig()))

	ids := []uuid.UUID{c.ID, a.ID, b.ID, a.ID, c.ID}

	cold, err := store.GetRecordsByIDs(context.Background(), sessionID, ids)
	require.NoError(t, err)
	require.Len(t, cold, 3)
	assert.Equal(t, []uuid.UUID{c.ID, a.ID, b.ID}, []uuid.UUID{cold[0].ID, cold[1].ID, cold[2].ID})
	callsAfterCold := backing.getCallCount()
	require.Equal(t, int64(1), callsAfterCold)

	warm, err := store.GetRecordsByIDs(context.Background(), sessionID, ids)
	require.NoError(t, err)
	assert.Equal(t, int64(0), backing.getCallCount()-callsAfterCold, "warm bulk read must not touch the backing store")
	assert.Len(t, warm, 3)
	for i := range cold {
		assert.Equal(t, cold[i], warm[i])
	}
}

func TestCachingStoreMissingIDReturnsErrContextNotFound(t *testing.T) {
	sessionID := uuid.New()
	a := contextCacheFakeRecord(3)
	a.SessionID = sessionID
	backing := newContextCacheFakeStore(a)
	store := NewCachingContextStore(backing, NewContextCache(DefaultContextCacheConfig()))

	_, err := store.GetRecordsByIDs(context.Background(), sessionID, []uuid.UUID{a.ID, uuid.New()})
	require.Error(t, err)
	var notFound *ErrContextNotFound
	assert.True(t, errors.As(err, &notFound))
}

func TestCachingStoreResolveHeadChainConsultsCache(t *testing.T) {
	sessionID := uuid.New()
	root := contextCacheFakeRecord(4)
	root.SessionID = sessionID
	mid := contextCacheFakeRecord(4)
	mid.SessionID = sessionID
	mid.ParentHeadID = &root.ID
	head := contextCacheFakeRecord(4)
	head.SessionID = sessionID
	head.ParentHeadID = &mid.ID

	backing := newContextCacheFakeStore(root, mid, head)
	cache := NewContextCache(DefaultContextCacheConfig())
	cache.Put(root)
	cache.Put(mid)
	cache.Put(head)
	store := NewCachingContextStore(backing, cache)

	chain, err := store.ResolveHeadChain(context.Background(), sessionID, head.ID, DefaultChainLimits())
	require.NoError(t, err)
	require.Len(t, chain, 3)
	assert.Equal(t, []uuid.UUID{root.ID, mid.ID, head.ID}, []uuid.UUID{chain[0].ID, chain[1].ID, chain[2].ID})
	assert.Equal(t, int64(0), backing.getCallCount(), "fully warm chain must not hit the backing store")
}

func TestLoadContextCacheConfigFromEnvDefaults(t *testing.T) {
	for _, name := range []string{
		EnvContextCacheMaxRecords,
		EnvContextCacheMaxBytes,
		EnvContextChainMaxHops,
		EnvContextChainMaxBytes,
	} {
		t.Setenv(name, "")
	}

	cfg, err := LoadContextCacheConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, int(10000), cfg.MaxRecords)
	assert.Equal(t, int64(67108864), cfg.MaxBytes)
	assert.Equal(t, 1024, cfg.ChainMaxHops)
	assert.Equal(t, int64(33554432), cfg.ChainMaxBytes)
}

func TestLoadContextCacheConfigFromEnvOverrides(t *testing.T) {
	t.Setenv(EnvContextCacheMaxRecords, "42")
	t.Setenv(EnvContextCacheMaxBytes, "2048")
	t.Setenv(EnvContextChainMaxHops, "7")
	t.Setenv(EnvContextChainMaxBytes, "4096")

	cfg, err := LoadContextCacheConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, 42, cfg.MaxRecords)
	assert.Equal(t, int64(2048), cfg.MaxBytes)
	assert.Equal(t, 7, cfg.ChainMaxHops)
	assert.Equal(t, int64(4096), cfg.ChainMaxBytes)
	assert.Equal(t, ChainLimits{MaxHops: 7, MaxBytes: 4096}, cfg.ChainLimits())
}

func TestLoadContextCacheConfigFromEnvValidation(t *testing.T) {
	cases := []struct {
		name string
		env  string
		val  string
	}{
		{"non-integer record cap", EnvContextCacheMaxRecords, "abc"},
		{"zero record cap", EnvContextCacheMaxRecords, "0"},
		{"negative byte cap", EnvContextCacheMaxBytes, "-1"},
		{"non-integer chain hops", EnvContextChainMaxHops, "lots"},
		{"zero chain bytes", EnvContextChainMaxBytes, "0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, name := range []string{
				EnvContextCacheMaxRecords,
				EnvContextCacheMaxBytes,
				EnvContextChainMaxHops,
				EnvContextChainMaxBytes,
			} {
				t.Setenv(name, "")
			}
			t.Setenv(tc.env, tc.val)

			_, err := LoadContextCacheConfigFromEnv()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.env)
		})
	}
}
