// Package retention evaluates the artifact retention policy and produces
// archive candidate previews without mutating artifact state or backing
// storage (FR-1..FR-4, NFR-2).
package retention

import (
	"errors"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

var errNotImplemented = errors.New("retention evaluator: not implemented")

const (
	DefaultLookbackWeeks           = 12
	DefaultNonLatestMinorGraceDays = 7
	DefaultLatestMinorGraceDays    = 14
)

// Config controls the retention policy. It is runtime-configurable so
// stewardship bounds can change without code changes or schema migrations
// (NFR-2).
type Config struct {
	LookbackWeeks           int
	NonLatestMinorGraceDays int
	LatestMinorGraceDays    int
	ExcludedKinds           []repository.ArtifactKind
	ExcludedApps            []string
}

// DefaultConfig returns the policy defaults from FR-2.
func DefaultConfig() Config {
	return Config{
		LookbackWeeks:           DefaultLookbackWeeks,
		NonLatestMinorGraceDays: DefaultNonLatestMinorGraceDays,
		LatestMinorGraceDays:    DefaultLatestMinorGraceDays,
	}
}

// Artifact is one published artifact considered by retention evaluation.
type Artifact struct {
	ArtifactID      string
	OwnerID         string
	OwnerFullName   string
	Kind            repository.ArtifactKind
	Version         string
	PublishedAt     time.Time
	Repository      string
	Digest          string
	StorageBackend  repository.StorageBackend
	TargetReference string
}

// ActivePromotion identifies a currently promoted artifact (an open SCD2
// promotion row).
type ActivePromotion struct {
	ArtifactID     string
	EnvironmentKey string
}

// ChartPin is one chart artifact -> pinned image artifact reference from
// artifact_link.
type ChartPin struct {
	ChartArtifactID  string
	PinnedArtifactID string
}

// Snapshot is the read-only repository state one evaluation runs against.
type Snapshot struct {
	Artifacts            []Artifact
	ActivePromotions     []ActivePromotion
	ChartPins            []ChartPin
	PreservedArtifactIDs []string
	Now                  time.Time
}

// Result is the candidate preview and summary counts to persist on an
// ArchivePlan (FR-4). Evaluation never mutates inputs or artifact state.
type Result struct {
	Plan       repository.ArchivePlan
	Candidates []repository.ArchiveCandidate
}

// Evaluate selects archive candidates under cfg and snapshot.
func Evaluate(cfg Config, snapshot Snapshot) (*Result, error) {
	return nil, errNotImplemented
}
