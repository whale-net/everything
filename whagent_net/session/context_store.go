package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/libs/go/s3"
)

// Default chain traversal bounds pinned by Q-CTX-2.
const (
	DefaultMaxChainHops  = 1024
	DefaultMaxChainBytes = 33554432 // 32 MiB
)

// ErrContextNotFound reports the IDs requested by GetRecordsByIDs that do
// not exist within the session.
type ErrContextNotFound struct {
	MissingIDs []uuid.UUID
}

func (e *ErrContextNotFound) Error() string {
	return fmt.Sprintf("context records not found: %v", e.MissingIDs)
}

// Sentinel errors returned by ResolveHeadChain.
var (
	ErrContextCycle              = errors.New("context chain cycle detected")
	ErrContextChainLimitExceeded = errors.New("context chain limit exceeded")
	ErrContextMissingLink        = errors.New("context chain link missing")
)

// ContextRecord is an immutable row in `context_record`. A record links to
// prior context through at most one mode: a single parent head ID or an
// explicit list of referenced IDs.
type ContextRecord struct {
	ID             uuid.UUID
	SessionID      uuid.UUID
	Kind           string
	ParentHeadID   *uuid.UUID
	ExplicitRefIDs []uuid.UUID
	Payload        []byte
	ByteSize       int64
	SHA256         string
	CreatedAt      time.Time
}

// PutContextRecordInput carries the payload and link metadata for storing a
// new immutable context record.
type PutContextRecordInput struct {
	SessionID      uuid.UUID
	Kind           string
	ParentHeadID   *uuid.UUID
	ExplicitRefIDs []uuid.UUID
	Payload        []byte
}

// ChainLimits bounds ResolveHeadChain traversal. Zero values mean unlimited
// unless the caller passes DefaultChainLimits when it wants the pinned caps.
type ChainLimits struct {
	MaxHops  int
	MaxBytes int64
}

// DefaultChainLimits returns the pinned default traversal bounds.
func DefaultChainLimits() ChainLimits {
	return ChainLimits{MaxHops: DefaultMaxChainHops, MaxBytes: DefaultMaxChainBytes}
}

// ContextStore is the only write/read surface for context records. Records
// are immutable after creation: no update or delete operations exist.
type ContextStore interface {
	PutRecord(ctx context.Context, in PutContextRecordInput) (ContextRecord, error)
	GetRecordsByIDs(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error)
	ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, limits ChainLimits) ([]ContextRecord, error)
	ArchiveSessionRecords(ctx context.Context, sessionID uuid.UUID) error
}

type contextStore struct {
	pool *pgxpool.Pool
	s3   *s3.Client
}

var _ ContextStore = contextStore{}

func (s contextStore) PutRecord(ctx context.Context, in PutContextRecordInput) (ContextRecord, error) {
	return ContextRecord{}, errors.New("not implemented")
}

func (s contextStore) GetRecordsByIDs(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]ContextRecord, error) {
	return nil, errors.New("not implemented")
}

func (s contextStore) ResolveHeadChain(ctx context.Context, sessionID, headID uuid.UUID, limits ChainLimits) ([]ContextRecord, error) {
	return nil, errors.New("not implemented")
}

func (s contextStore) ArchiveSessionRecords(ctx context.Context, sessionID uuid.UUID) error {
	return errors.New("not implemented")
}
