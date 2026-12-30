// Package retention evaluates the artifact retention policy and produces
// archive candidate previews without mutating artifact state or backing
// storage (FR-1..FR-4, NFR-2).
package retention

import (
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/whale-net/everything/libs/go/semver"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

const (
	DefaultLookbackWeeks           = 12
	DefaultNonLatestMinorGraceDays = 7
	DefaultLatestMinorGraceDays    = 14
)

// Reason strings recorded on archive candidates and protected artifacts.
const (
	ReasonSupersededNonLatest = "superseded patch beyond non-latest minor grace window"
	ReasonSupersededLatest    = "superseded patch beyond latest minor grace window"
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

func (c Config) normalized() (Config, error) {
	if c.LookbackWeeks < 0 || c.NonLatestMinorGraceDays < 0 || c.LatestMinorGraceDays < 0 {
		return Config{}, errors.New("retention config: windows must not be negative")
	}
	if c.LookbackWeeks == 0 {
		c.LookbackWeeks = DefaultLookbackWeeks
	}
	if c.NonLatestMinorGraceDays == 0 {
		c.NonLatestMinorGraceDays = DefaultNonLatestMinorGraceDays
	}
	if c.LatestMinorGraceDays == 0 {
		c.LatestMinorGraceDays = DefaultLatestMinorGraceDays
	}
	return c, nil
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

type versionInfo struct {
	parsed     bool
	isFirmware bool
	build      int64
	semver     semver.Version
	major      int
	minor      int
	patchOrN   int64
}

type minorKey struct {
	ownerID string
	kind    repository.ArtifactKind
	major   int
	minor   int
}

type lineInfo struct {
	latestPatch int64
	hasParsed   bool
}

type protectionCause struct {
	promoted bool
	pinned   bool
}

// Evaluate selects archive candidates under cfg and snapshot.
func Evaluate(cfg Config, snapshot Snapshot) (*Result, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	if snapshot.Now.IsZero() {
		return nil, errors.New("retention evaluation: snapshot Now must be set")
	}

	excludedKinds := make(map[repository.ArtifactKind]bool, len(cfg.ExcludedKinds))
	for _, k := range cfg.ExcludedKinds {
		excludedKinds[k] = true
	}
	excludedApps := make(map[string]bool, len(cfg.ExcludedApps))
	for _, a := range cfg.ExcludedApps {
		if a != "" {
			excludedApps[a] = true
		}
	}
	preserved := make(map[string]bool, len(snapshot.PreservedArtifactIDs))
	for _, id := range snapshot.PreservedArtifactIDs {
		if id != "" {
			preserved[id] = true
		}
	}

	infos := make(map[string]versionInfo, len(snapshot.Artifacts))
	artifactsByID := make(map[string]Artifact, len(snapshot.Artifacts))
	ownerKindLatestLine := make(map[string][2]int) // owner+kind -> {major, minor}
	lines := make(map[minorKey]*lineInfo)

	for _, a := range snapshot.Artifacts {
		artifactsByID[a.ArtifactID] = a
		info, ok := parseVersion(a)
		infos[a.ArtifactID] = info
		if !ok {
			continue
		}

		ownerKey := ownerGroupKey(a)
		if info.isFirmware {
			// All sequential firmware builds of an app map to one minor line.
			okKey := minorKey{ownerID: ownerKey, kind: a.Kind}
			li := lines[okKey]
			if li == nil {
				li = &lineInfo{hasParsed: true}
				lines[okKey] = li
			}
			if info.patchOrN > li.latestPatch {
				li.latestPatch = info.patchOrN
			}
		} else {
			okKey := minorKey{ownerID: ownerKey, kind: a.Kind, major: info.major, minor: info.minor}
			li := lines[okKey]
			if li == nil {
				li = &lineInfo{hasParsed: true}
				lines[okKey] = li
			}
			if int64(info.semver.Patch) > li.latestPatch {
				li.latestPatch = int64(info.semver.Patch)
			}
			lineKey := string(a.Kind) + ":" + ownerKey
			cur, exists := ownerKindLatestLine[lineKey]
			if !exists || info.major > cur[0] || (info.major == cur[0] && info.minor > cur[1]) {
				ownerKindLatestLine[lineKey] = [2]int{info.major, info.minor}
			}
		}
	}

	isLatestPatch := func(a Artifact, info versionInfo) bool {
		if !info.valid() {
			return false
		}
		ownerKey := ownerGroupKey(a)
		if info.isFirmware {
			if a.Kind != repository.ArtifactKindFirmware {
				return false
			}
			li := lines[minorKey{ownerID: ownerKey, kind: a.Kind}]
			return li != nil && li.latestPatch == info.patchOrN
		}
		li := lines[minorKey{ownerID: ownerKey, kind: a.Kind, major: info.major, minor: info.minor}]
		return li != nil && li.latestPatch == int64(info.semver.Patch)
	}

	// Protection seeds: currently promoted artifacts and retained latest-patch charts.
	protected := make(map[string]protectionCause)
	for _, ap := range snapshot.ActivePromotions {
		if ap.ArtifactID == "" {
			continue
		}
		c := protected[ap.ArtifactID]
		c.promoted = true
		protected[ap.ArtifactID] = c
	}
	queue := make([]string, 0)
	seen := make(map[string]bool)
	enqueue := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		queue = append(queue, id)
	}
	for _, a := range snapshot.Artifacts {
		info := infos[a.ArtifactID]
		if a.Kind == repository.ArtifactKindChart && isLatestPatch(a, info) {
			enqueue(a.ArtifactID)
		}
	}
	for id := range protected {
		enqueue(id)
	}
	// Only promoted charts and retained latest-patch charts propagate pins.
	for id := range protected {
		if !protected[id].promoted {
			continue
		}
		if a, ok := artifactsByID[id]; ok && a.Kind == repository.ArtifactKindChart {
			enqueue(id)
		}
	}
	pinsByChart := make(map[string][]string)
	for _, p := range snapshot.ChartPins {
		if p.ChartArtifactID == "" || p.PinnedArtifactID == "" {
			continue
		}
		pinsByChart[p.ChartArtifactID] = append(pinsByChart[p.ChartArtifactID], p.PinnedArtifactID)
	}
	for len(queue) > 0 {
		chartID := queue[0]
		queue = queue[1:]
		for _, pinnedID := range pinsByChart[chartID] {
			c := protected[pinnedID]
			c.pinned = true
			protected[pinnedID] = c
			if a, ok := artifactsByID[pinnedID]; ok && a.Kind == repository.ArtifactKindChart {
				enqueue(pinnedID)
			}
		}
	}
	// A chart protected for any reason (e.g. preserved or pinned itself) was
	// added to protected during the BFS; propagate its pins too if it is a chart.
	for changed := true; changed; {
		changed = false
		for chartID := range protected {
			a, ok := artifactsByID[chartID]
			if !ok || a.Kind != repository.ArtifactKindChart {
				continue
			}
			for _, pinnedID := range pinsByChart[chartID] {
				if !protected[pinnedID].pinned {
					c := protected[pinnedID]
					c.pinned = true
					protected[pinnedID] = c
					changed = true
				}
			}
		}
	}

	lookback := time.Duration(cfg.LookbackWeeks) * 7 * 24 * time.Hour
	nonLatestGrace := time.Duration(cfg.NonLatestMinorGraceDays) * 24 * time.Hour
	latestGrace := time.Duration(cfg.LatestMinorGraceDays) * 24 * time.Hour

	var protectedCount, excludedCount, preservedCount, candidateCount int32
	candidates := make([]repository.ArchiveCandidate, 0)

	for _, a := range snapshot.Artifacts {
		info := infos[a.ArtifactID]
		ownerKey := ownerGroupKey(a)

		// Config exclusions take precedence in accounting.
		if excludedKinds[a.Kind] || excludedApps[a.OwnerID] || excludedApps[a.OwnerFullName] {
			excludedCount++
			continue
		}
		if preserved[a.ArtifactID] {
			preservedCount++
			continue
		}
		if !info.valid() {
			// Unparseable versions are retained rather than guessed at.
			protectedCount++
			continue
		}
		if isLatestPatch(a, info) {
			protectedCount++
			continue
		}

		cause := protected[a.ArtifactID]
		if cause.promoted || cause.pinned {
			protectedCount++
			continue
		}

		isLatestMinorLine := info.isFirmware
		if !info.isFirmware {
			lineKey := string(a.Kind) + ":" + ownerKey
			latest := ownerKindLatestLine[lineKey]
			isLatestMinorLine = info.major == latest[0] && info.minor == latest[1]
		}
		grace := nonLatestGrace
		reason := ReasonSupersededNonLatest
		if isLatestMinorLine {
			grace = latestGrace
			reason = ReasonSupersededLatest
		}

		age := snapshot.Now.Sub(a.PublishedAt)
		if age < grace {
			protectedCount++
			continue
		}
		if age > lookback {
			// Outside the configured lookback window; not evaluated as candidate.
			protectedCount++
			continue
		}

		candidateCount++
		candidates = append(candidates, repository.ArchiveCandidate{
			ArtifactID:      a.ArtifactID,
			OwnerID:         a.OwnerID,
			OwnerFullName:   a.OwnerFullName,
			Kind:            a.Kind,
			Version:         a.Version,
			StorageBackend:  a.StorageBackend,
			TargetReference: a.TargetReference,
			Reason:          reason,
			Preserved:       false,
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].OwnerFullName != candidates[j].OwnerFullName {
			return candidates[i].OwnerFullName < candidates[j].OwnerFullName
		}
		if candidates[i].Kind != candidates[j].Kind {
			return candidates[i].Kind < candidates[j].Kind
		}
		if candidates[i].Version != candidates[j].Version {
			return candidates[i].Version < candidates[j].Version
		}
		return candidates[i].ArtifactID < candidates[j].ArtifactID
	})

	plan := repository.ArchivePlan{
		CreatedAt:      snapshot.Now,
		Status:         repository.ArchivePlanStatusAccumulated,
		ProtectedCount: protectedCount,
		ExcludedCount:  excludedCount,
		PreservedCount: preservedCount,
		CandidateCount: candidateCount,
	}
	return &Result{Plan: plan, Candidates: candidates}, nil
}

func (v versionInfo) valid() bool { return v.parsed }

func ownerGroupKey(a Artifact) string {
	if a.OwnerID != "" {
		return a.OwnerID
	}
	return a.OwnerFullName
}

func parseVersion(a Artifact) (versionInfo, bool) {
	if a.Kind == repository.ArtifactKindFirmware {
		n, ok := parseFirmwareBuild(a.Version)
		if !ok {
			return versionInfo{}, false
		}
		return versionInfo{parsed: true, isFirmware: true, build: n, patchOrN: n}, true
	}
	v, err := semver.Parse(a.Version)
	if err != nil {
		return versionInfo{}, false
	}
	return versionInfo{
		parsed:   true,
		semver:   v,
		major:    v.Major,
		minor:    v.Minor,
		patchOrN: int64(v.Patch),
	}, true
}

func parseFirmwareBuild(version string) (int64, bool) {
	if len(version) < 2 || version[0] != 'b' {
		return 0, false
	}
	n, err := strconv.ParseInt(version[1:], 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
