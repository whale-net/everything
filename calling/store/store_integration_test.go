//go:build integration

// Proves calling/store's admission, dial claim, charge and stop-switch rules
// hold against real Postgres with migration 002 applied. Needs a Docker
// daemon. Run it with:
//
//	bazel test //calling/store:store_integration_test --test_output=all
package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/calling/migrate/schema"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
)

const callingStoreIssuer = "https://sso.example/realms/whale"

var (
	callingStoreDay0     = time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	callingStoreOperator = store.Identity{Iss: callingStoreIssuer, Sub: "operator"}
)

// callingStoreTester is the n-th tester's Keycloak identity.
func callingStoreTester(n int) store.Identity {
	return store.Identity{Iss: callingStoreIssuer, Sub: fmt.Sprintf("tester-%02d", n)}
}

// newCallingStoreFixture returns a Store over a database migrated with the
// real migration files, and the dbtest handle for raw SQL checks.
func newCallingStoreFixture(t *testing.T) (*store.Store, *dbtest.Postgres) {
	t.Helper()
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir).Up())

	return store.New(db.Pool), db
}

// openCallingStoreForTests turns calling on, as the operator would.
func openCallingStoreForTests(t *testing.T, ctx context.Context, s *store.Store) {
	t.Helper()
	require.NoError(t, s.SetStopSwitch(ctx, false, callingStoreOperator))
}

// addCallingStoreTester puts a tester on the list, agreed the day before.
func addCallingStoreTester(t *testing.T, ctx context.Context, s *store.Store, who store.Identity) {
	t.Helper()
	_, err := s.AddTesterEntry(ctx, store.TesterEntry{
		Tester:         who,
		AgreedAt:       callingStoreDay0.Add(-24 * time.Hour),
		WordingVersion: "v1",
		AddedBy:        callingStoreOperator,
	})
	require.NoError(t, err)
}

// callingStoreAdmission is a start from the operator's form under the
// suggested limits: 30 s ring plus 10 minutes is 630 reserved seconds.
func callingStoreAdmission(who store.Identity, key string, at time.Time) store.AdmitTestCallInput {
	return store.AdmitTestCallInput{
		ID:                  uuid.New(),
		Direction:           "outbound",
		Tester:              who,
		StartedBy:           callingStoreOperator,
		WhagentNetSessionID: "ws-" + key,
		RoundName:           "round-1",
		StartKey:            key,
		RingSeconds:         30,
		MaxSeconds:          600,
		RequestedAt:         at,
		Limits:              store.DailyLimits{MaxCalls: 20, MaxReservedSeconds: 210 * 60},
	}
}

func callingStorePtr[T any](v T) *T { return &v }

// countCallingStoreRows counts rows in one of this package's own tables.
func countCallingStoreRows(t *testing.T, ctx context.Context, db *dbtest.Postgres, table string) int {
	t.Helper()
	var n int
	require.NoError(t, db.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n))
	return n
}

type callingStoreResult struct {
	call store.TestCall
	err  error
}

// admitCallingStoreAtOnce releases every start at the same moment.
func admitCallingStoreAtOnce(ctx context.Context, s *store.Store, ins []store.AdmitTestCallInput) []callingStoreResult {
	results := make([]callingStoreResult, len(ins))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range ins {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i].call, results[i].err = s.AdmitTestCall(ctx, ins[i])
		}(i)
	}
	close(start)
	wg.Wait()
	return results
}

func countCallingStoreErr(rs []callingStoreResult, target error) (admitted, refused int) {
	for _, r := range rs {
		switch {
		case r.err == nil:
			admitted++
		case errors.Is(r.err, target):
			refused++
		}
	}
	return admitted, refused
}

func TestCallingStoreRefusesEverythingWhileStopped(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	addCallingStoreTester(t, ctx, s, callingStoreTester(1))

	// The switch is seeded stopped, so nothing is admitted until the operator
	// turns calling on.
	st, err := s.StopSwitch(ctx)
	require.NoError(t, err)
	assert.True(t, st.Stopped)

	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(callingStoreTester(1), "k-stopped", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrCallingStopped)
	assert.Equal(t, 0, countCallingStoreRows(t, ctx, db, "test_call"), "a refused start writes no call row")
}

func TestCallingStoreStopSwitchRecordsWhoChangedIt(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	addCallingStoreTester(t, ctx, s, callingStoreTester(1))

	openCallingStoreForTests(t, ctx, s)
	st, err := s.StopSwitch(ctx)
	require.NoError(t, err)
	assert.False(t, st.Stopped)
	require.NotNil(t, st.ChangedBy)
	assert.Equal(t, callingStoreOperator, *st.ChangedBy)

	require.NoError(t, s.SetStopSwitch(ctx, true, callingStoreOperator))
	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(callingStoreTester(1), "k-after-stop", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrCallingStopped, "a stop refuses every new call")
}

func TestCallingStoreMissingLimitRefusesEveryCall(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	addCallingStoreTester(t, ctx, s, callingStoreTester(1))
	openCallingStoreForTests(t, ctx, s)

	noCalls := callingStoreAdmission(callingStoreTester(1), "k-no-calls-limit", callingStoreDay0)
	noCalls.Limits.MaxCalls = 0
	_, err := s.AdmitTestCall(ctx, noCalls)
	assert.ErrorIs(t, err, store.ErrLimitNotSet)

	noMinutes := callingStoreAdmission(callingStoreTester(1), "k-no-minutes-limit", callingStoreDay0)
	noMinutes.Limits.MaxReservedSeconds = 0
	_, err = s.AdmitTestCall(ctx, noMinutes)
	assert.ErrorIs(t, err, store.ErrLimitNotSet)

	assert.Equal(t, 0, countCallingStoreRows(t, ctx, db, "test_call"))
}

func TestCallingStoreRefusesWithoutCurrentTesterEntry(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	openCallingStoreForTests(t, ctx, s)

	_, err := s.AdmitTestCall(ctx, callingStoreAdmission(callingStoreTester(2), "k-no-entry", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrNoTesterEntry, "a person never on the list is not rung")

	addCallingStoreTester(t, ctx, s, callingStoreTester(2))
	require.NoError(t, s.EndTesterEntry(ctx, callingStoreTester(2), callingStoreDay0))

	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(callingStoreTester(2), "k-ended-entry", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrNoTesterEntry, "an ended entry refuses")
	assert.Equal(t, 0, countCallingStoreRows(t, ctx, db, "test_call"))
}

func TestCallingStoreEndedEntryIsKeptAndReAddable(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(3)
	addCallingStoreTester(t, ctx, s, who)

	_, err := s.AddTesterEntry(ctx, store.TesterEntry{
		Tester: who, AgreedAt: callingStoreDay0, WordingVersion: "v1", AddedBy: callingStoreOperator,
	})
	assert.ErrorIs(t, err, store.ErrTesterHasEntry, "one current entry per tester")

	require.NoError(t, s.EndTesterEntry(ctx, who, callingStoreDay0))
	_, err = s.CurrentTesterEntry(ctx, who)
	assert.ErrorIs(t, err, store.ErrNotFound)

	// Entries are ended, never deleted: the ended row stays.
	assert.Equal(t, 1, countCallingStoreRows(t, ctx, db, "tester_entry"))

	_, err = s.AddTesterEntry(ctx, store.TesterEntry{
		Tester: who, AgreedAt: callingStoreDay0, WordingVersion: "v2", AddedBy: callingStoreOperator,
	})
	require.NoError(t, err, "a tester may agree again after an ended entry")
	assert.Equal(t, 2, countCallingStoreRows(t, ctx, db, "tester_entry"))
}

func TestCallingStoreRefusesSecondOpenCallForTester(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(4)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	first, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-open-1", callingStoreDay0))
	require.NoError(t, err)

	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-open-2", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrTesterHasOpenCall)

	// "May still be live" counts as open, so still refused.
	require.NoError(t, s.SetTestCallState(ctx, first.ID, store.CallStateMayStillBeLive, callingStoreDay0, nil, nil))
	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-open-3", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrTesterHasOpenCall)

	// Once the call has ended, the tester can be called again.
	outcome := store.OutcomeUnknown
	require.NoError(t, s.SetTestCallState(ctx, first.ID, store.CallStateEnded, callingStoreDay0, &outcome, callingStorePtr(store.ReasonStopAll)))
	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-open-4", callingStoreDay0))
	assert.NoError(t, err)
}

func TestCallingStoreRepeatedStartKeyGivesOneCall(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(5)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	first, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-twice", callingStoreDay0))
	require.NoError(t, err)

	// Pressing start again with the same key returns the call already made.
	again, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-twice", callingStoreDay0))
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, 1, countCallingStoreRows(t, ctx, db, "test_call"))

	// The same key for a different tester is not theirs to reuse.
	_, err = s.AdmitTestCall(ctx, callingStoreAdmission(callingStoreTester(6), "k-twice", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrStartKeyUsed)
}

func TestCallingStoreConcurrentSameKeyGivesOneCall(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(7)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	ins := make([]store.AdmitTestCallInput, 8)
	for i := range ins {
		ins[i] = callingStoreAdmission(who, "k-double-click", callingStoreDay0)
	}
	results := admitCallingStoreAtOnce(ctx, s, ins)

	var ids []uuid.UUID
	for _, r := range results {
		require.NoError(t, r.err)
		ids = append(ids, r.call.ID)
	}
	for _, id := range ids {
		assert.Equal(t, ids[0], id, "every double-press returns the same call")
	}
	assert.Equal(t, 1, countCallingStoreRows(t, ctx, db, "test_call"))
}

func TestCallingStoreConcurrentStartsGiveOneTesterOneCall(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(8)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	// Distinct keys, one tester: two live calls must never both get through.
	ins := make([]store.AdmitTestCallInput, 8)
	for i := range ins {
		ins[i] = callingStoreAdmission(who, fmt.Sprintf("k-one-tester-%02d", i), callingStoreDay0)
	}
	results := admitCallingStoreAtOnce(ctx, s, ins)
	admitted, refused := countCallingStoreErr(results, store.ErrTesterHasOpenCall)
	assert.Equal(t, 1, admitted)
	assert.Equal(t, len(ins)-1, refused)
	assert.Equal(t, 1, countCallingStoreRows(t, ctx, db, "test_call"))
}

func TestCallingStoreConcurrentStartsCannotPassCallLimit(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	openCallingStoreForTests(t, ctx, s)

	const testers, limit = 12, 5
	ins := make([]store.AdmitTestCallInput, testers)
	for i := range ins {
		addCallingStoreTester(t, ctx, s, callingStoreTester(10+i))
		ins[i] = callingStoreAdmission(callingStoreTester(10+i), fmt.Sprintf("k-calls-%02d", i), callingStoreDay0)
		ins[i].Limits.MaxCalls = limit
	}

	results := admitCallingStoreAtOnce(ctx, s, ins)
	admitted, refused := countCallingStoreErr(results, store.ErrDailyCallLimit)
	assert.Equal(t, limit, admitted, "exactly the limit gets through")
	assert.Equal(t, testers-limit, refused, "the rest are refused with the call limit")
	assert.Equal(t, limit, countCallingStoreRows(t, ctx, db, "test_call"))
}

func TestCallingStoreConcurrentStartsCannotPassMinuteLimit(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	openCallingStoreForTests(t, ctx, s)

	// Each call reserves 30 + 600 = 630 s. Three fit exactly in 1890 s.
	const testers, fit = 10, 3
	ins := make([]store.AdmitTestCallInput, testers)
	for i := range ins {
		addCallingStoreTester(t, ctx, s, callingStoreTester(30+i))
		ins[i] = callingStoreAdmission(callingStoreTester(30+i), fmt.Sprintf("k-minutes-%02d", i), callingStoreDay0)
		ins[i].Limits.MaxReservedSeconds = 630 * fit
	}

	results := admitCallingStoreAtOnce(ctx, s, ins)
	admitted, refused := countCallingStoreErr(results, store.ErrDailyMinuteLimit)
	assert.Equal(t, fit, admitted)
	assert.Equal(t, testers-fit, refused)

	var reserved int
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT COALESCE(SUM(reserved_seconds), 0) FROM test_call`).Scan(&reserved))
	assert.Equal(t, 630*fit, reserved, "the stored reservations never pass the limit")
}

func TestCallingStoreDailyLimitResetsByUTCDay(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	addCallingStoreTester(t, ctx, s, callingStoreTester(40))
	addCallingStoreTester(t, ctx, s, callingStoreTester(41))
	openCallingStoreForTests(t, ctx, s)

	lateDay1 := time.Date(2027, 1, 2, 23, 59, 0, 0, time.UTC)
	earlyDay2 := time.Date(2027, 1, 3, 0, 1, 0, 0, time.UTC)

	one := callingStoreAdmission(callingStoreTester(40), "k-day-1a", lateDay1)
	one.Limits.MaxCalls = 1
	_, err := s.AdmitTestCall(ctx, one)
	require.NoError(t, err)

	two := callingStoreAdmission(callingStoreTester(41), "k-day-1b", lateDay1)
	two.Limits.MaxCalls = 1
	_, err = s.AdmitTestCall(ctx, two)
	assert.ErrorIs(t, err, store.ErrDailyCallLimit, "same UTC day, limit already reached")

	next := callingStoreAdmission(callingStoreTester(41), "k-day-2", earlyDay2)
	next.Limits.MaxCalls = 1
	_, err = s.AdmitTestCall(ctx, next)
	assert.NoError(t, err, "the next UTC day starts with an empty count")
}

func TestCallingStoreRejectsIncompleteOrOutOfRangeStart(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	addCallingStoreTester(t, ctx, s, callingStoreTester(50))
	openCallingStoreForTests(t, ctx, s)

	ring0 := callingStoreAdmission(callingStoreTester(50), "k-ring0", callingStoreDay0)
	ring0.RingSeconds = 0
	_, err := s.AdmitTestCall(ctx, ring0)
	assert.ErrorIs(t, err, store.ErrInvalidTiming)

	over := callingStoreAdmission(callingStoreTester(50), "k-over", callingStoreDay0)
	over.MaxSeconds = 601
	_, err = s.AdmitTestCall(ctx, over)
	assert.ErrorIs(t, err, store.ErrInvalidTiming, "no call longer than 10 minutes")

	noRound := callingStoreAdmission(callingStoreTester(50), "k-no-round", callingStoreDay0)
	noRound.RoundName = ""
	_, err = s.AdmitTestCall(ctx, noRound)
	assert.ErrorIs(t, err, store.ErrIncompleteRecord)

	// The ten-minute maximum itself is allowed.
	atMax := callingStoreAdmission(callingStoreTester(50), "k-at-max", callingStoreDay0)
	atMax.MaxSeconds = 600
	_, err = s.AdmitTestCall(ctx, atMax)
	assert.NoError(t, err)

	assert.Equal(t, 1, countCallingStoreRows(t, ctx, db, "test_call"), "only the valid start wrote a row")
}

func TestCallingStoreRecordHoldsTesterBothWaysAndStartedBy(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(60)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	in := callingStoreAdmission(who, "k-record", callingStoreDay0)
	c, err := s.AdmitTestCall(ctx, in)
	require.NoError(t, err)

	assert.Equal(t, in.ID, c.ID, "calling's own id is the key, made before the dial")
	assert.Equal(t, "outbound", c.Direction)
	assert.Equal(t, who, c.ActedFor)
	assert.Equal(t, who, c.Payer, "the tester is both the person acted for and the payer")
	assert.Equal(t, callingStoreOperator, c.StartedBy, "the operator who started it, in its own field")
	assert.Equal(t, "ws-k-record", c.WhagentNetSessionID)
	assert.Equal(t, "round-1", c.RoundName)
	assert.Equal(t, 630, c.ReservedSeconds, "reservation is ring time plus maximum length")
	assert.Equal(t, store.CallStateRequested, c.State)
	assert.Nil(t, c.Outcome, "outcome is unknown until the call ends")
	assert.Nil(t, c.TwilioCallSID)
	assert.Nil(t, c.DialClaimedAt)
	assert.False(t, c.SessionClosed)
}

func TestCallingStoreDialIsClaimedOnce(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(70)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-dial", callingStoreDay0))
	require.NoError(t, err)

	// A restart or a lost reply races for the dial. Exactly one claim wins.
	const racers = 8
	wins := make([]bool, racers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ok, err := s.ClaimTestCallDial(ctx, c.ID, callingStoreDay0)
			assert.NoError(t, err)
			wins[i] = ok
		}(i)
	}
	close(start)
	wg.Wait()

	won := 0
	for _, w := range wins {
		if w {
			won++
		}
	}
	assert.Equal(t, 1, won, "Twilio receives at most one dial")

	again, err := s.ClaimTestCallDial(ctx, c.ID, callingStoreDay0)
	require.NoError(t, err)
	assert.False(t, again, "a later retry cannot dial again")

	got, err := s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, store.CallStateDialling, got.State)
	assert.NotNil(t, got.DialClaimedAt)
}

func TestCallingStoreCallLifecycleKeepsTwilioIDsBesideTheRecord(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(80)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-life", callingStoreDay0))
	require.NoError(t, err)

	ringing := callingStoreDay0.Add(2 * time.Second)
	require.NoError(t, s.SetTestCallTwilio(ctx, c.ID, callingStorePtr("CA1111"), callingStorePtr("queued")))
	require.NoError(t, s.SetTestCallState(ctx, c.ID, store.CallStateRinging, ringing, nil, nil))
	require.NoError(t, s.SetTestCallState(ctx, c.ID, store.CallStateLive, callingStoreDay0.Add(9*time.Second), nil, nil))

	// Nil Twilio values leave the stored ones as they are.
	require.NoError(t, s.SetTestCallTwilio(ctx, c.ID, nil, callingStorePtr("in-progress")))

	outcome := store.OutcomeCompleted
	end := callingStoreDay0.Add(70 * time.Second)
	require.NoError(t, s.SetTestCallState(ctx, c.ID, store.CallStateEnded, end, &outcome, callingStorePtr(store.ReasonMaxLength)))
	require.NoError(t, s.SetTestCallTwilio(ctx, c.ID, nil, callingStorePtr("completed")))

	got, err := s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, store.CallStateEnded, got.State)
	require.NotNil(t, got.Outcome)
	assert.Equal(t, store.OutcomeCompleted, *got.Outcome)
	require.NotNil(t, got.Reason)
	assert.Equal(t, store.ReasonMaxLength, *got.Reason)
	require.NotNil(t, got.TwilioCallSID)
	assert.Equal(t, "CA1111", *got.TwilioCallSID)
	require.NotNil(t, got.TwilioStatus)
	assert.Equal(t, "completed", *got.TwilioStatus)
	require.NotNil(t, got.RingingAt)
	assert.True(t, got.RingingAt.Equal(ringing))
	require.NotNil(t, got.PickedUpAt)
	require.NotNil(t, got.EndedAt)

	// An ended call is not moved again.
	err = s.SetTestCallState(ctx, c.ID, store.CallStateEnded, end, &outcome, nil)
	assert.ErrorIs(t, err, store.ErrCallEnded)

	// Twilio's id is unique and is not the key.
	other, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-life-2", callingStoreDay0.Add(time.Hour)))
	require.NoError(t, err)
	err = s.SetTestCallTwilio(ctx, other.ID, callingStorePtr("CA1111"), nil)
	assert.Error(t, err, "a Twilio id cannot sit on two calls")

	// The schema refuses an ended call with no outcome, even when the code
	// above is bypassed.
	pendingWho := callingStoreTester(81)
	addCallingStoreTester(t, ctx, s, pendingWho)
	pending, err := s.AdmitTestCall(ctx, callingStoreAdmission(pendingWho, "k-life-3", callingStoreDay0.Add(2*time.Hour)))
	require.NoError(t, err)
	_, err = db.Pool.Exec(ctx, `UPDATE test_call SET state = 'ended', ended_at = NOW() WHERE id = $1`, pending.ID)
	assert.Error(t, err, "ended without an outcome is refused by the schema")
}

func TestCallingStoreLiveStateIsStoredAsItChanges(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(90)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-live", callingStoreDay0))
	require.NoError(t, err)

	mustEnd := callingStoreDay0.Add(11 * time.Minute)
	err = s.SetLiveState(ctx, store.LiveState{CallID: c.ID})
	assert.ErrorIs(t, err, store.ErrIncompleteRecord, "a live state needs a time to be over by")

	require.NoError(t, s.SetLiveState(ctx, store.LiveState{
		CallID: c.ID, LiveSessionID: callingStorePtr("sess-1"), MustEndBy: mustEnd,
	}))
	require.NoError(t, s.SetLiveState(ctx, store.LiveState{
		CallID: c.ID, LiveSessionID: callingStorePtr("sess-1"), OpeningDone: true, MustEndBy: mustEnd,
	}))

	var opening bool
	var session *string
	require.NoError(t, db.Pool.QueryRow(ctx,
		`SELECT opening_done, live_session_id FROM test_call_live WHERE call_id = $1`, c.ID).Scan(&opening, &session))
	assert.True(t, opening, "the later write replaces the earlier one")
	require.NotNil(t, session)
	assert.Equal(t, "sess-1", *session)
}

func TestCallingStoreUnpricedChargeReadsAsUnknownNotZero(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(100)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-charge", callingStoreDay0))
	require.NoError(t, err)

	// Nothing reported yet: the line charge is unknown, not zero.
	require.NoError(t, s.SetTestCallCharge(ctx, store.Charge{CallID: c.ID, Part: store.ChargePartLine}))
	parts := chargesByPart(t, ctx, s, c.ID)
	line, ok := parts[store.ChargePartLine]
	require.True(t, ok, "a part with no reported amount still has a row")
	assert.Nil(t, line.Amount, "an unreported amount is unknown, never zero")
	assert.Nil(t, line.Currency)
	assert.Nil(t, line.Source)

	// Twilio reports the price later.
	require.NoError(t, s.SetTestCallCharge(ctx, store.Charge{
		CallID: c.ID, Part: store.ChargePartLine,
		Amount: callingStorePtr("0.012345"), Currency: callingStorePtr("USD"), Source: callingStorePtr("twilio"),
	}))
	line = chargesByPart(t, ctx, s, c.ID)[store.ChargePartLine]
	require.NotNil(t, line.Amount)
	assert.Equal(t, "0.012345", *line.Amount)
	require.NotNil(t, line.Currency)
	assert.Equal(t, "USD", *line.Currency)

	// A later unknown never overwrites a reported amount.
	require.NoError(t, s.SetTestCallCharge(ctx, store.Charge{CallID: c.ID, Part: store.ChargePartLine}))
	line = chargesByPart(t, ctx, s, c.ID)[store.ChargePartLine]
	require.NotNil(t, line.Amount, "a reported amount survives an unknown write")
	assert.Equal(t, "0.012345", *line.Amount)
}

// callingStoreAdmissionNoSession is a start made before the whagent-net
// session exists: the session id is empty.
func callingStoreAdmissionNoSession(who store.Identity, key string, at time.Time) store.AdmitTestCallInput {
	in := callingStoreAdmission(who, key, at)
	in.WhagentNetSessionID = ""
	return in
}

func TestCallingStoreAdmitsThenSetsSessionIDOnceBeforeDial(t *testing.T) {
	ctx := context.Background()
	s, db := newCallingStoreFixture(t)
	who := callingStoreTester(120)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	// Admission before the session exists: the id is empty and the limit
	// reservation is still taken.
	c, err := s.AdmitTestCall(ctx, callingStoreAdmissionNoSession(who, "k-nosession", callingStoreDay0))
	require.NoError(t, err)
	assert.Equal(t, "", c.WhagentNetSessionID)
	assert.Equal(t, 630, c.ReservedSeconds, "the limit reservation is taken at admission")

	// No dial may be claimed while the id is empty.
	ok, err := s.ClaimTestCallDial(ctx, c.ID, callingStoreDay0)
	assert.ErrorIs(t, err, store.ErrSessionIDEmpty)
	assert.False(t, ok, "nobody is dialled on an incomplete record")

	// The database itself refuses to claim a dial on an incomplete record.
	_, err = db.Pool.Exec(ctx, `UPDATE test_call SET dial_claimed_at = $2 WHERE id = $1`, c.ID, callingStoreDay0)
	assert.Error(t, err, "migration 003 requires the session id once the dial is claimed")

	got, err := s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Nil(t, got.DialClaimedAt)
	assert.Equal(t, store.CallStateRequested, got.State)

	// Setting the id once works, and the same id again is a no-op.
	require.NoError(t, s.SetSessionID(ctx, c.ID, "ws-set-once"))
	require.NoError(t, s.SetSessionID(ctx, c.ID, "ws-set-once"), "the same id again is a no-op")

	// A different id is refused and the first id stands.
	assert.ErrorIs(t, s.SetSessionID(ctx, c.ID, "ws-other"), store.ErrSessionIDAlreadySet)
	got, err = s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, "ws-set-once", got.WhagentNetSessionID)

	// The dial is now claimed, and a set after the claim is refused.
	ok, err = s.ClaimTestCallDial(ctx, c.ID, callingStoreDay0)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.ErrorIs(t, s.SetSessionID(ctx, c.ID, "ws-set-once"), store.ErrSessionIDAfterDial)
	assert.ErrorIs(t, s.SetSessionID(ctx, c.ID, "ws-late"), store.ErrSessionIDAfterDial)
	got, err = s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, "ws-set-once", got.WhagentNetSessionID)

	// An empty id is refused, and a call that is not there is not found.
	assert.ErrorIs(t, s.SetSessionID(ctx, c.ID, ""), store.ErrSessionIDEmpty)
	assert.ErrorIs(t, s.SetSessionID(ctx, uuid.New(), "ws-missing"), store.ErrNotFound)
}

func TestCallingStoreChargesAreStoredPerPart(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(110)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmission(who, "k-parts", callingStoreDay0))
	require.NoError(t, err)

	require.NoError(t, s.SetTestCallCharge(ctx, store.Charge{
		CallID: c.ID, Part: store.ChargePartConversationRelay,
		Amount: callingStorePtr("0.050000"), Currency: callingStorePtr("USD"), Source: callingStorePtr("twilio"),
	}))
	require.NoError(t, s.SetTestCallCharge(ctx, store.Charge{CallID: c.ID, Part: store.ChargePartVoicemailDetect}))
	require.NoError(t, s.SetTestCallCharge(ctx, store.Charge{CallID: c.ID, Part: store.ChargePartLine}))

	parts := chargesByPart(t, ctx, s, c.ID)
	assert.Len(t, parts, 3, "one row per part: line, ConversationRelay, voicemail detection")
	require.NotNil(t, parts[store.ChargePartConversationRelay].Amount)
	assert.Nil(t, parts[store.ChargePartVoicemailDetect].Amount)
	assert.Nil(t, parts[store.ChargePartLine].Amount)
}

func chargesByPart(t *testing.T, ctx context.Context, s *store.Store, callID uuid.UUID) map[store.ChargePart]store.Charge {
	t.Helper()
	cs, err := s.ListTestCallCharges(ctx, callID)
	require.NoError(t, err)
	out := make(map[store.ChargePart]store.Charge, len(cs))
	for _, c := range cs {
		out[c.Part] = c
	}
	return out
}

// Every column in calling's test-call tables is checked by name, so a column
// that could hold a number cannot be added without this test failing.
func TestCallingStoreSchemaHasNoPhoneNumberColumn(t *testing.T) {
	ctx := context.Background()
	_, db := newCallingStoreFixture(t)

	rows, err := db.Pool.Query(ctx, `
		SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name IN ('tester_entry', 'test_call', 'test_call_live', 'test_call_charge', 'stop_switch')`)
	require.NoError(t, err)
	defer rows.Close()

	seen := 0
	for rows.Next() {
		var table, column string
		require.NoError(t, rows.Scan(&table, &column))
		seen++
		for _, banned := range []string{"phone", "msisdn", "number", "mobile", "e164", "tel"} {
			assert.NotContains(t, column, banned, "%s.%s looks like it could hold a phone number", table, column)
		}
	}
	require.NoError(t, rows.Err())
	assert.Greater(t, seen, 20, "the migration's tables were read")
}

// TestCallingStoreConcurrentSessionIDSetsLeaveOneID proves the session id is
// written once even when setters race: one id is stored and every other setter
// is refused with a fixed code.
func TestCallingStoreConcurrentSessionIDSetsLeaveOneID(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(130)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmissionNoSession(who, "k-race-session", callingStoreDay0))
	require.NoError(t, err)

	const racers = 8
	errs := make([]error, racers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = s.SetSessionID(ctx, c.ID, fmt.Sprintf("ws-race-%d", i))
		}(i)
	}
	close(start)
	wg.Wait()

	winners := 0
	winner := ""
	for i, err := range errs {
		if err == nil {
			winners++
			winner = fmt.Sprintf("ws-race-%d", i)
			continue
		}
		assert.ErrorIs(t, err, store.ErrSessionIDAlreadySet)
	}
	require.Equal(t, 1, winners, "exactly one session id is written")

	got, err := s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, winner, got.WhagentNetSessionID)
	assert.Nil(t, got.DialClaimedAt, "setting the session id does not claim the dial")
}

// TestCallingStoreEmptySessionIDStillHoldsAdmissionRules proves accepting an
// empty session id changes nothing else: bad timing, an unset limit and a
// missing tester entry are still refused, a claim on a missing call is not
// found, and refused empty-id claims do not spend the one dial claim.
func TestCallingStoreEmptySessionIDStillHoldsAdmissionRules(t *testing.T) {
	ctx := context.Background()
	s, _ := newCallingStoreFixture(t)
	who := callingStoreTester(131)
	addCallingStoreTester(t, ctx, s, who)
	openCallingStoreForTests(t, ctx, s)

	bad := callingStoreAdmissionNoSession(who, "k-empty-bad", callingStoreDay0)
	bad.RingSeconds = 0
	_, err := s.AdmitTestCall(ctx, bad)
	assert.ErrorIs(t, err, store.ErrInvalidTiming)

	unlimited := callingStoreAdmissionNoSession(who, "k-empty-nolimit", callingStoreDay0)
	unlimited.Limits = store.DailyLimits{}
	_, err = s.AdmitTestCall(ctx, unlimited)
	assert.ErrorIs(t, err, store.ErrLimitNotSet)

	stranger := callingStoreTester(132)
	_, err = s.AdmitTestCall(ctx, callingStoreAdmissionNoSession(stranger, "k-empty-stranger", callingStoreDay0))
	assert.ErrorIs(t, err, store.ErrNoTesterEntry)

	c, err := s.AdmitTestCall(ctx, callingStoreAdmissionNoSession(who, "k-empty-ok", callingStoreDay0))
	require.NoError(t, err)
	assert.Equal(t, 630, c.ReservedSeconds, "the limit reservation is taken at admission")

	ok, err := s.ClaimTestCallDial(ctx, uuid.New(), callingStoreDay0)
	assert.False(t, ok)
	assert.ErrorIs(t, err, store.ErrNotFound)

	for i := 0; i < 2; i++ {
		ok, err = s.ClaimTestCallDial(ctx, c.ID, callingStoreDay0)
		assert.ErrorIs(t, err, store.ErrSessionIDEmpty)
		assert.False(t, ok)
	}

	require.NoError(t, s.SetSessionID(ctx, c.ID, "ws-empty-ok"))
	ok, err = s.ClaimTestCallDial(ctx, c.ID, callingStoreDay0)
	require.NoError(t, err)
	assert.True(t, ok, "the refused empty claims did not spend the dial")

	got, err := s.GetTestCall(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, store.CallStateDialling, got.State)
	assert.NotNil(t, got.DialClaimedAt)
}
