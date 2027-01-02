package conversation

import (
	"context"
	"sync"
	"time"
)

// Record is the host's stored conversation for one user. The host owns the
// table; this package reads and writes it only through Store.
type Record struct {
	SessionID string
	// Issuer and Subject are the identity SessionID was started for.
	Issuer  string
	Subject string
	// LatestTurn is the last turn whagent-net accepted on SessionID; zero
	// before the first.
	LatestTurn int32
	// Replaced is set when a send replaced an ended session with SessionID.
	// The next accepted turn clears it, so Read reports it until then.
	Replaced bool
}

// Store is the host's conversation storage. Lock must exclude other callers
// for the same user across replicas, so concurrent first messages start one
// session.
type Store interface {
	// Lock takes the per-user lock and returns the func that releases it.
	Lock(ctx context.Context, userID string) (unlock func(), err error)
	// Get returns the user's record; ok is false when none exists.
	Get(ctx context.Context, userID string) (rec Record, ok bool, err error)
	// Put stores rec as the user's record, replacing any prior one. A zero
	// Record clears it.
	Put(ctx context.Context, userID string, rec Record) error
}

// Reservation is the hook's answer to a send.
type Reservation struct {
	// Allowed is false when the host refuses the send.
	Allowed bool
	// RetryAt is when the user may try again; zero when the hook gives none.
	RetryAt time.Time
}

// Hook is the host's before-send gate. Reserve runs before anything is sent.
// Release runs exactly once when an allowed send is not accepted as a turn,
// so the host can return its reservation.
type Hook interface {
	Reserve(ctx context.Context, user User) (Reservation, error)
	Release(ctx context.Context, user User)
}

// MemoryStore is an in-process Store for tests and single-replica hosts. Its
// locks do not span replicas.
type MemoryStore struct {
	mu      sync.Mutex
	records map[string]Record
	locks   map[string]chan struct{}
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		records: make(map[string]Record),
		locks:   make(map[string]chan struct{}),
	}
}

// Lock takes userID's lock, returning early with ctx's error if ctx ends first.
func (m *MemoryStore) Lock(ctx context.Context, userID string) (func(), error) {
	m.mu.Lock()
	ch, ok := m.locks[userID]
	if !ok {
		ch = make(chan struct{}, 1)
		m.locks[userID] = ch
	}
	m.mu.Unlock()

	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Get returns userID's record; ok is false when none exists.
func (m *MemoryStore) Get(_ context.Context, userID string) (Record, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[userID]
	return rec, ok, nil
}

// Put stores rec as userID's record.
func (m *MemoryStore) Put(_ context.Context, userID string, rec Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[userID] = rec
	return nil
}
