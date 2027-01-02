//go:build integration

// Real-Postgres coverage for the scheduled speech cost warning check
// (speech_cost.go): one WARNING per stale NULL-cost speech_usage row,
// across repeated runs, a worker restart, and concurrent workers, plus
// batching and the young/priced exclusions.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

func speechCostSession(t *testing.T, ctx context.Context, store *session.Store) *session.Session {
	t.Helper()
	sess := newTestSessionRow(t, ctx, store)
	model := "speech-cost-model"
	def := &session.AgentDefinition{
		AgentID:  "speech-cost-agent-" + uuid.NewString(),
		Model:    &model,
		MaxTurns: 10,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess.SessionID, def.ID))
	return sess
}

func speechCostSeedUsage(t *testing.T, ctx context.Context, store *session.Store, db *dbtest.Postgres, sessionID uuid.UUID, direction session.SpeechDirection, model string, at time.Time, generationID *string, cost *float64) uuid.UUID {
	t.Helper()
	payer := session.Subject{
		Iss:  "https://issuer.example.com",
		Sub:  "speech-cost-payer-" + uuid.NewString(),
		Kind: session.SubjectKindHuman,
	}
	id, err := store.Speech().BeginRequest(ctx, sessionID, payer, direction, model)
	require.NoError(t, err)
	require.NoError(t, store.Speech().SettleRequest(ctx, id, generationID, cost))
	_, err = db.Pool.Exec(ctx, `UPDATE speech_usage SET requested_at = $2 WHERE id = $1`, id, at)
	require.NoError(t, err)
	return id
}

func speechCostFlaggedAt(t *testing.T, ctx context.Context, db *dbtest.Postgres, id uuid.UUID) *time.Time {
	t.Helper()
	var flagged *time.Time
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT unknown_cost_flagged_at FROM speech_usage WHERE id = $1
	`, id).Scan(&flagged))
	return flagged
}

func speechCostRecordAttrs(r slog.Record) map[string]any {
	attrs := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	return attrs
}

func TestRunSpeechCostCheck_FlagsStaleUnknownOnceAcrossRunsRestartsAndWorkers(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	old := time.Now().Add(-25 * time.Hour).UTC().Truncate(time.Microsecond)

	gen := "gen-speech-cost"
	withGen := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old, &gen, nil)
	noGen := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", old.Add(time.Minute), nil, nil)

	warnings := captureWarnings(t)
	res, err := (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Flagged)

	recs := warnings()
	require.Len(t, recs, 2)

	byRecord := map[uuid.UUID]map[string]any{}
	for _, r := range recs {
		assert.Equal(t, SpeechCostUnknownMessage, r.Message)
		attrs := speechCostRecordAttrs(r)
		id, ok := attrs["record_id"].(uuid.UUID)
		require.True(t, ok, "record_id must be logged as a uuid, got %T", attrs["record_id"])
		byRecord[id] = attrs
	}
	require.Contains(t, byRecord, withGen)
	require.Contains(t, byRecord, noGen)

	genAttrs := byRecord[withGen]
	assert.Equal(t, sess.SessionID, genAttrs["session_id"])
	assert.Equal(t, "stt-model", genAttrs["model"])
	assert.Equal(t, string(session.SpeechToText), genAttrs["direction"])
	reqAt, ok := genAttrs["requested_at"].(time.Time)
	require.True(t, ok, "requested_at must be logged as a time.Time, got %T", genAttrs["requested_at"])
	assert.WithinDuration(t, old, reqAt, time.Second)
	assert.Equal(t, gen, genAttrs["generation_id"])

	noGenAttrs := byRecord[noGen]
	assert.Equal(t, sess.SessionID, noGenAttrs["session_id"])
	assert.Equal(t, "tts-model", noGenAttrs["model"])
	assert.Equal(t, string(session.TextToSpeech), noGenAttrs["direction"])
	assert.NotContains(t, noGenAttrs, "generation_id", "a missing generation id must be omitted, not logged empty")

	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, withGen))
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, noGen))

	res, err = (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.Flagged, "repeated runs must not re-flag already-warned records")
	assert.Len(t, warnings(), 2)

	restarted := session.New(db.Pool, nil)
	res, err = (&Activities{Store: restarted}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.Flagged, "a worker restart must not re-flag already-warned records")
	assert.Len(t, warnings(), 2)

	raced := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old.Add(2*time.Minute), nil, nil)
	stores := []*session.Store{session.New(db.Pool, nil), session.New(db.Pool, nil)}
	results := make([]SpeechCostCheckResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, s := range stores {
		wg.Add(1)
		go func(i int, s *session.Store) {
			defer wg.Done()
			results[i], errs[i] = (&Activities{Store: s}).RunSpeechCostCheck(ctx)
		}(i, s)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, 1, results[0].Flagged+results[1].Flagged, "concurrent workers must split the single raced record")

	recs = warnings()
	require.Len(t, recs, 3)
	racedWarnings := 0
	for _, r := range recs {
		if speechCostRecordAttrs(r)["record_id"] == raced {
			racedWarnings++
			assert.Equal(t, SpeechCostUnknownMessage, r.Message)
		}
	}
	assert.Equal(t, 1, racedWarnings, "the raced record must be logged exactly once across both workers")
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, raced))
}

func TestRunSpeechCostCheck_IgnoresYoungAndPricedRecords(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	old := time.Now().Add(-25 * time.Hour).UTC()
	young := time.Now().Add(-time.Hour).UTC()
	almostOld := time.Now().Add(-23*time.Hour - 55*time.Minute).UTC()

	youngID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", young, nil, nil)
	almostID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", almostOld, nil, nil)
	nonZeroCost := 0.25
	pricedID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", old, nil, &nonZeroCost)
	zeroCost := 0.0
	zeroPricedID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", old, nil, &zeroCost)
	control := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "m", old.Add(time.Minute), nil, nil)

	warnings := captureWarnings(t)
	res, err := (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Flagged)

	recs := warnings()
	require.Len(t, recs, 1)
	assert.Equal(t, control, speechCostRecordAttrs(recs[0])["record_id"])

	for _, id := range []uuid.UUID{youngID, almostID, pricedID, zeroPricedID} {
		assert.Nil(t, speechCostFlaggedAt(t, ctx, db, id), "record %s is under 24h old or has a cost and must not be flagged", id)
	}
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, control))
}

func TestRunSpeechCostCheck_ReportsMoreThanOneBatchInOneRun(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	old := time.Now().Add(-25 * time.Hour).UTC()

	total := SpeechCostBatchSize + 5
	want := make(map[uuid.UUID]bool, total)
	for i := 0; i < total; i++ {
		at := old.Add(time.Duration(i) * time.Second)
		id := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "batch-model", at, nil, nil)
		want[id] = true
	}

	warnings := captureWarnings(t)
	res, err := (&Activities{Store: store}).RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Equal(t, total, res.Flagged, "one run must work through every batch")

	recs := warnings()
	require.Len(t, recs, total)
	got := make(map[uuid.UUID]int, total)
	for _, r := range recs {
		assert.Equal(t, SpeechCostUnknownMessage, r.Message)
		id, ok := speechCostRecordAttrs(r)["record_id"].(uuid.UUID)
		require.True(t, ok, "record_id must be logged as a uuid, got %T", id)
		got[id]++
	}
	for id := range want {
		assert.Equal(t, 1, got[id], "record %s must be reported exactly once", id)
	}
}

// speechCostTestProvider is a fake OpenRouter generation endpoint for the
// speech cost fill tests. It answers GET /generation?id=<id> from mutable
// per-generation state so a test can make a cost available later, rate
// limit, or fail a record.
type speechCostTestProvider struct {
	mu         sync.Mutex
	costs      map[string]float64
	timedCosts map[string]speechCostTimedCost
	rateLimits map[string]int
	retryAfter map[string]string
	failures   map[string]int
	lookups    map[string]int
	now        time.Time
	secret     string
	srv        *httptest.Server
}

type speechCostTimedCost struct {
	cost float64
	at   time.Time
}

func newSpeechCostTestProvider(t *testing.T) *speechCostTestProvider {
	t.Helper()
	p := &speechCostTestProvider{
		costs:      map[string]float64{},
		timedCosts: map[string]speechCostTimedCost{},
		rateLimits: map[string]int{},
		retryAfter: map[string]string{},
		failures:   map[string]int{},
		lookups:    map[string]int{},
		secret:     "speech-cost-secret-response-body",
	}
	p.srv = httptest.NewServer(http.HandlerFunc(p.handle))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *speechCostTestProvider) client() *llm.Client {
	return llm.NewClient("test-key", p.srv.URL)
}

func (p *speechCostTestProvider) setCost(gen string, cost float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.costs[gen] = cost
}

func (p *speechCostTestProvider) setTimedCost(gen string, cost float64, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.timedCosts[gen] = speechCostTimedCost{cost: cost, at: at}
}

func (p *speechCostTestProvider) setNow(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = now
}

func (p *speechCostTestProvider) setRateLimit(gen string, times int, retryAfter string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rateLimits[gen] = times
	p.retryAfter[gen] = retryAfter
}

func (p *speechCostTestProvider) setFailure(gen string, status int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failures[gen] = status
}

func (p *speechCostTestProvider) lookupCount(gen string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lookups[gen]
}

func (p *speechCostTestProvider) totalLookups() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for _, n := range p.lookups {
		total += n
	}
	return total
}

func (p *speechCostTestProvider) handle(w http.ResponseWriter, r *http.Request) {
	gen := r.URL.Query().Get("id")
	p.mu.Lock()
	p.lookups[gen]++
	if remaining := p.rateLimits[gen]; remaining > 0 {
		p.rateLimits[gen] = remaining - 1
		retryAfter := p.retryAfter[gen]
		p.mu.Unlock()
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"message":"` + p.secret + `"}}`))
		return
	}
	if status := p.failures[gen]; status != 0 {
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(`{"error":{"message":"` + p.secret + `"}}`))
		return
	}
	cost, found := p.costs[gen]
	if !found {
		if timed, ok := p.timedCosts[gen]; ok && !p.now.IsZero() && !p.now.Before(timed.at) {
			cost, found = timed.cost, true
		}
	}
	p.mu.Unlock()
	if !found {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":{"message":"` + p.secret + `"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"data":{"total_cost":%v}}`, cost)
}

func speechCostReadRow(t *testing.T, ctx context.Context, db *dbtest.Postgres, id uuid.UUID) (*float64, time.Time) {
	t.Helper()
	var cost *float64
	var requestedAt time.Time
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT cost_usd, requested_at FROM speech_usage WHERE id = $1
	`, id).Scan(&cost, &requestedAt))
	return cost, requestedAt
}

func speechCostRowCount(t *testing.T, ctx context.Context, db *dbtest.Postgres, sessionID uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM speech_usage WHERE session_id = $1`, sessionID).Scan(&n))
	return n
}

// speechCostAllLogs captures every slog record (any level) until restored.
type speechCostAllLogs struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (c *speechCostAllLogs) Enabled(context.Context, slog.Level) bool { return true }
func (c *speechCostAllLogs) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recs = append(c.recs, r)
	return nil
}
func (c *speechCostAllLogs) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *speechCostAllLogs) WithGroup(string) slog.Handler      { return c }

func captureSpeechCostLogs(t *testing.T) func() []slog.Record {
	t.Helper()
	prev := slog.Default()
	c := &speechCostAllLogs{}
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func() []slog.Record {
		c.mu.Lock()
		defer c.mu.Unlock()
		return append([]slog.Record(nil), c.recs...)
	}
}

func TestRunSpeechCostFill_FillsAvailableCostOnSameRowAndLeavesUnavailable(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	provider := newSpeechCostTestProvider(t)

	genAvailable := "gen-available"
	genZero := "gen-zero"
	genUnavailable := "gen-unavailable"
	genKnown := "gen-known"
	provider.setCost(genAvailable, 0.0042)
	provider.setCost(genZero, 0)

	old := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Microsecond)
	availID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", old, &genAvailable, nil)
	zeroID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old.Add(time.Second), &genZero, nil)
	unavailID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", old.Add(2*time.Second), &genUnavailable, nil)
	noGenID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old.Add(3*time.Second), nil, nil)
	knownCost := 0.5
	knownID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old.Add(4*time.Second), &genKnown, &knownCost)

	countBefore := speechCostRowCount(t, ctx, db, sess.SessionID)
	logs := captureSpeechCostLogs(t)
	acts := &Activities{Store: store, LLM: provider.client()}

	res, err := acts.RunSpeechCostFill(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Filled, "both the available and the reported-zero cost are filled")
	assert.Equal(t, 1, res.StillUnknown, "only the record whose cost is not available yet stays unknown")

	availCost, availAt := speechCostReadRow(t, ctx, db, availID)
	require.NotNil(t, availCost)
	assert.InDelta(t, 0.0042, *availCost, 1e-12)
	assert.True(t, availAt.Equal(old), "filling must not change requested_at")

	zeroCost, zeroAt := speechCostReadRow(t, ctx, db, zeroID)
	require.NotNil(t, zeroCost, "a reported zero is stored as a known cost, not NULL")
	assert.Equal(t, 0.0, *zeroCost)
	assert.True(t, zeroAt.Equal(old.Add(time.Second)))

	unavailCost, unavailAt := speechCostReadRow(t, ctx, db, unavailID)
	assert.Nil(t, unavailCost, "an unavailable cost stays NULL; nothing is ever estimated")
	assert.True(t, unavailAt.Equal(old.Add(2*time.Second)))

	noGenCost, _ := speechCostReadRow(t, ctx, db, noGenID)
	assert.Nil(t, noGenCost)
	stillKnown, _ := speechCostReadRow(t, ctx, db, knownID)
	require.NotNil(t, stillKnown)
	assert.Equal(t, knownCost, *stillKnown)

	assert.Equal(t, countBefore, speechCostRowCount(t, ctx, db, sess.SessionID), "filling updates the same rows and adds none")
	assert.Equal(t, 1, provider.lookupCount(genAvailable))
	assert.Equal(t, 1, provider.lookupCount(genZero))
	assert.Equal(t, 1, provider.lookupCount(genUnavailable))
	assert.Zero(t, provider.lookupCount(genKnown), "a record with a known cost is never looked up")
	assert.Equal(t, 3, provider.totalLookups(), "records without a generation id are never looked up")

	var fillInfo int
	for _, r := range logs() {
		if r.Level >= slog.LevelWarn {
			t.Errorf("unexpected warning for an expected not-available-yet outcome: %s attrs=%v", r.Message, speechCostRecordAttrs(r))
		}
		if r.Level == slog.LevelInfo && r.Message == "speech cost fill finished" {
			fillInfo++
			attrs := speechCostRecordAttrs(r)
			assert.Equal(t, int64(2), attrs["filled"])
			assert.Equal(t, int64(1), attrs["still_unknown"])
		}
	}
	assert.Equal(t, 1, fillInfo, "each run logs one INFO line with the filled and still-unknown counts")

	// The unavailable record is filled on a later run once the provider reports it.
	provider.setCost(genUnavailable, 0.01)
	res, err = acts.RunSpeechCostFill(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Filled)
	assert.Zero(t, res.StillUnknown)
	unavailCost, unavailAt = speechCostReadRow(t, ctx, db, unavailID)
	require.NotNil(t, unavailCost)
	assert.InDelta(t, 0.01, *unavailCost, 1e-12)
	assert.True(t, unavailAt.Equal(old.Add(2*time.Second)))
	assert.Equal(t, countBefore, speechCostRowCount(t, ctx, db, sess.SessionID))
}

func TestRunSpeechCostFill_OldRecordFilledNoWarningAndClearsStaleCount(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	provider := newSpeechCostTestProvider(t)

	genOld := "gen-old-available"
	genFlagged := "gen-flagged-available"
	provider.setCost(genOld, 0.02)
	provider.setCost(genFlagged, 0.03)

	old := time.Now().Add(-25 * time.Hour).UTC().Truncate(time.Microsecond)
	oldID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", old, &genOld, nil)
	flaggedID := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", old.Add(time.Minute), &genFlagged, nil)
	_, err := db.Pool.Exec(ctx, `UPDATE speech_usage SET unknown_cost_flagged_at = NOW() WHERE id = $1`, flaggedID)
	require.NoError(t, err)

	vis := session.SessionVisibility{Caller: sess.Subject}
	before, err := store.Speech().CountStaleUnknown(ctx, vis, SpeechCostStaleAfter)
	require.NoError(t, err)
	assert.Equal(t, int64(2), before, "both 25-hour-old unknown records count before the fill")
	countBefore := speechCostRowCount(t, ctx, db, sess.SessionID)

	logs := captureSpeechCostLogs(t)
	acts := &Activities{Store: store, LLM: provider.client()}
	fillRes, err := acts.RunSpeechCostFill(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, fillRes.Filled)
	assert.Zero(t, fillRes.StillUnknown)
	checkRes, err := acts.RunSpeechCostCheck(ctx)
	require.NoError(t, err)
	assert.Zero(t, checkRes.Flagged, "both records are priced so the stale check flags nothing")

	for _, r := range logs() {
		if r.Level >= slog.LevelWarn {
			t.Errorf("a 25-hour-old record whose cost became available must not log a warning: %s attrs=%v", r.Message, speechCostRecordAttrs(r))
		}
	}

	after, err := store.Speech().CountStaleUnknown(ctx, vis, SpeechCostStaleAfter)
	require.NoError(t, err)
	assert.Zero(t, after, "a filled record no longer counts as a stale unknown, whether or not it was flagged earlier")

	oldCost, oldAt := speechCostReadRow(t, ctx, db, oldID)
	require.NotNil(t, oldCost)
	assert.InDelta(t, 0.02, *oldCost, 1e-12)
	assert.True(t, oldAt.Equal(old))
	flaggedCost, flaggedAt := speechCostReadRow(t, ctx, db, flaggedID)
	require.NotNil(t, flaggedCost)
	assert.InDelta(t, 0.03, *flaggedCost, 1e-12)
	assert.True(t, flaggedAt.Equal(old.Add(time.Minute)))
	assert.Equal(t, countBefore, speechCostRowCount(t, ctx, db, sess.SessionID))
}

func TestRunSpeechCostFill_MoreThanOnePageRateLimitAndOneFailure(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	provider := newSpeechCostTestProvider(t)

	total := SpeechCostBatchSize + 7
	const failIdx = 10
	const transientLimitedIdx = 30
	const permanentLimitedIdx = 50

	old := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Microsecond)
	ids := make([]uuid.UUID, total)
	for i := 0; i < total; i++ {
		gen := fmt.Sprintf("gen-batch-%02d", i)
		direction := session.SpeechToText
		if i%2 == 1 {
			direction = session.TextToSpeech
		}
		ids[i] = speechCostSeedUsage(t, ctx, store, db, sess.SessionID, direction, "batch-model", old.Add(time.Duration(i)*time.Second), &gen, nil)
		switch i {
		case failIdx:
			provider.setFailure(gen, http.StatusInternalServerError)
		case transientLimitedIdx:
			provider.setCost(gen, 0.05)
			provider.setRateLimit(gen, 2, "3")
		case permanentLimitedIdx:
			provider.setCost(gen, 0.06)
			provider.setRateLimit(gen, SpeechCostMaxRateLimitWaits+1, "2")
		default:
			provider.setCost(gen, 0.001*float64(i%5+1))
		}
	}
	require.Greater(t, total, SpeechCostBatchSize, "the test needs more records than one page")
	require.Less(t, transientLimitedIdx, SpeechCostBatchSize, "the transient rate limit must fall on the first page")
	require.GreaterOrEqual(t, permanentLimitedIdx, SpeechCostBatchSize, "the permanent rate limit must fall on a later page")

	origSleep := speechCostSleep
	t.Cleanup(func() { speechCostSleep = origSleep })
	var sleepsMu sync.Mutex
	var sleeps []time.Duration
	speechCostSleep = func(_ context.Context, d time.Duration) error {
		sleepsMu.Lock()
		defer sleepsMu.Unlock()
		sleeps = append(sleeps, d)
		return nil
	}

	logs := captureSpeechCostLogs(t)
	acts := &Activities{Store: store, LLM: provider.client()}
	res, err := acts.RunSpeechCostFill(ctx)
	require.NoError(t, err)
	assert.Equal(t, total-2, res.Filled, "every record except the 500 and the permanently rate-limited one must be filled")
	assert.Equal(t, 2, res.StillUnknown)

	for i := range ids {
		cost, _ := speechCostReadRow(t, ctx, db, ids[i])
		switch i {
		case failIdx, permanentLimitedIdx:
			assert.Nil(t, cost, "record %d must stay NULL so a later run can retry it", i)
		default:
			require.NotNil(t, cost, "record %d must be filled across pages, a rate limit and another record failing", i)
		}
	}

	countDuration := func(d time.Duration) int {
		n := 0
		for _, s := range sleeps {
			if s == d {
				n++
			}
		}
		return n
	}
	assert.Equal(t, 2, countDuration(3*time.Second), "the transiently rate-limited record waits its Retry-After twice, then succeeds")
	assert.Equal(t, SpeechCostMaxRateLimitWaits, countDuration(2*time.Second), "the permanently rate-limited record waits the bounded number of times")

	warns := 0
	for _, r := range logs() {
		attrs := speechCostRecordAttrs(r)
		if r.Level >= slog.LevelWarn {
			warns++
			for k, v := range attrs {
				assert.NotContains(t, fmt.Sprint(v), provider.secret, "log attr %q must not contain the response body", k)
			}
			assert.NotContains(t, r.Message, provider.secret)
		}
		if r.Level == slog.LevelInfo && r.Message == "speech cost fill finished" {
			assert.Equal(t, int64(total-2), attrs["filled"])
			assert.Equal(t, int64(2), attrs["still_unknown"])
		}
	}
	assert.Equal(t, 2, warns, "only the 500 and the exhausted rate limit log WARNING")
}

func TestSpeechCostWorkflow_FillStepFailureStillFlagsStaleRecords(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)

	old := time.Now().Add(-25 * time.Hour).UTC().Truncate(time.Microsecond)
	gen := "gen-stale-fill-fails"
	id := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", old, &gen, nil)

	// LLM nil makes the whole fill step fail; flagging must still run.
	acts := &Activities{Store: store}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(acts.RunSpeechCostFill, activity.RegisterOptions{Name: ActivityRunSpeechCostFill})
	env.RegisterActivityWithOptions(acts.RunSpeechCostCheck, activity.RegisterOptions{Name: ActivityRunSpeechCostCheck})

	env.ExecuteWorkflow(SpeechCostWorkflow)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError(), "a failed fill step must not fail the workflow")
	var result SpeechCostCheckResult
	require.NoError(t, env.GetWorkflowResult(&result))
	assert.Equal(t, 1, result.Flagged, "stale records are flagged even when the fill step fails entirely")
	assert.NotNil(t, speechCostFlaggedAt(t, ctx, db, id))
	cost, _ := speechCostReadRow(t, ctx, db, id)
	assert.Nil(t, cost)
}

func TestRunSpeechCostFill_RepeatedRunsAndConcurrentWorkersLeaveSameResult(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)
	provider := newSpeechCostTestProvider(t)

	type seededCost struct {
		id   uuid.UUID
		gen  string
		cost float64
		at   time.Time
	}
	seed := func(prefix string, n int, start time.Time) []seededCost {
		out := make([]seededCost, 0, n)
		for i := 0; i < n; i++ {
			gen := fmt.Sprintf("%s-%d", prefix, i)
			cost := 0.001 * float64(i+1)
			at := start.Add(time.Duration(i) * time.Second)
			id := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.SpeechToText, "stt-model", at, &gen, nil)
			provider.setCost(gen, cost)
			out = append(out, seededCost{id: id, gen: gen, cost: cost, at: at})
		}
		return out
	}
	old := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Microsecond)
	sequential := seed("gen-seq", 4, old)

	acts := &Activities{Store: store, LLM: provider.client()}
	res, err := acts.RunSpeechCostFill(ctx)
	require.NoError(t, err)
	assert.Equal(t, 4, res.Filled)
	assert.Zero(t, res.StillUnknown)
	assert.Equal(t, 4, provider.totalLookups())

	res, err = acts.RunSpeechCostFill(ctx)
	require.NoError(t, err)
	assert.Zero(t, res.Filled, "running twice must not fill anything again")
	assert.Zero(t, res.StillUnknown)
	assert.Equal(t, 4, provider.totalLookups(), "a known cost is never looked up a second time")

	parallel := seed("gen-par", 6, old.Add(time.Hour))
	stores := []*session.Store{session.New(db.Pool, nil), session.New(db.Pool, nil)}
	const workers = 2
	results := make([]SpeechCostFillResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a := &Activities{Store: stores[i], LLM: provider.client()}
			results[i], errs[i] = a.RunSpeechCostFill(ctx)
		}(i)
	}
	wg.Wait()
	for i := range errs {
		require.NoError(t, errs[i])
	}

	all := append(append([]seededCost{}, sequential...), parallel...)
	assert.Equal(t, len(all), speechCostRowCount(t, ctx, db, sess.SessionID), "no extra speech_usage rows are created")
	for _, s := range all {
		cost, at := speechCostReadRow(t, ctx, db, s.id)
		require.NotNil(t, cost, "record %s must be filled", s.gen)
		assert.InDelta(t, s.cost, *cost, 1e-12, "record %s must keep its exact reported cost", s.gen)
		assert.True(t, at.Equal(s.at), "record %s requested_at must be unchanged", s.gen)
	}
	for _, s := range parallel {
		assert.GreaterOrEqual(t, provider.lookupCount(s.gen), 1, "record %s must be tried", s.gen)
	}
}

func speechCostRunWorkflowTick(t *testing.T, store *session.Store, client *llm.Client, start time.Time) SpeechCostCheckResult {
	t.Helper()
	acts := &Activities{Store: store, LLM: client}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartTime(start)
	env.RegisterActivityWithOptions(acts.RunSpeechCostFill, activity.RegisterOptions{Name: ActivityRunSpeechCostFill})
	env.RegisterActivityWithOptions(acts.RunSpeechCostCheck, activity.RegisterOptions{Name: ActivityRunSpeechCostCheck})

	env.ExecuteWorkflow(SpeechCostWorkflow)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var result SpeechCostCheckResult
	require.NoError(t, env.GetWorkflowResult(&result))
	return result
}

func TestRunSpeechCostFill_CostAvailableWithinOneHourAtLongestInterval(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	sess := speechCostSession(t, ctx, store)

	t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", "45m")
	interval, err := SpeechCostInterval()
	require.NoError(t, err)
	require.Equal(t, MaxSpeechCostCheckInterval, interval)
	require.Less(t, interval, time.Hour, "the longest allowed interval must leave margin inside one hour")

	provider := newSpeechCostTestProvider(t)
	gen := "gen-latency"
	cost := 0.07
	fakeStart := time.Now().UTC().Truncate(time.Microsecond)
	availableAt := fakeStart.Add(10 * time.Minute)
	provider.setTimedCost(gen, cost, availableAt)
	provider.setNow(fakeStart)

	id := speechCostSeedUsage(t, ctx, store, db, sess.SessionID, session.TextToSpeech, "tts-model", fakeStart, &gen, nil)

	first := speechCostRunWorkflowTick(t, store, provider.client(), fakeStart)
	assert.Zero(t, first.Flagged)
	notYet, at := speechCostReadRow(t, ctx, db, id)
	assert.Nil(t, notYet, "before the provider reports a cost the record stays NULL")
	assert.True(t, at.Equal(fakeStart))

	nextTick := fakeStart.Add(interval)
	provider.setNow(nextTick)
	second := speechCostRunWorkflowTick(t, store, provider.client(), nextTick)
	assert.Zero(t, second.Flagged)

	filled, at := speechCostReadRow(t, ctx, db, id)
	require.NotNil(t, filled, "the next tick under the longest allowed interval must fill the available cost")
	assert.InDelta(t, cost, *filled, 1e-12)
	assert.True(t, at.Equal(fakeStart))
	assert.Equal(t, 1, speechCostRowCount(t, ctx, db, sess.SessionID))
	assert.Less(t, nextTick.Sub(availableAt), time.Hour,
		"a cost that became available must be on the record within one hour at the longest interval")
}
