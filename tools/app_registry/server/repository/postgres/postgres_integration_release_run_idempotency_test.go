//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/tools/app_registry/migrate/schema"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/handlers"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func keyedReleaseRun(workflowID, key string) repository.ReleaseRun {
	run := newReleaseRun(workflowID)
	run.IdempotencyKey = key
	return run
}

func countReleaseRuns(t *testing.T, reg *Registry) int {
	t.Helper()
	var n int
	if err := reg.pool.QueryRow(context.Background(), `SELECT count(*) FROM release_run`).Scan(&n); err != nil {
		t.Fatalf("count release_run: %v", err)
	}
	return n
}

// A second CreateReleaseRun with a used key is rejected with
// ErrIdempotencyKeyExists (not the in-progress conflict), and the key looks
// the original run back up -- also after that run went terminal.
func TestReleaseRun_IdempotencyKey_DuplicateRejectedAndLookedUp(t *testing.T) {
	reg, _ := newTestRegistry(t)
	targets := []repository.ReleaseRunTarget{{OwnerFullName: "acme-widget", Kind: repository.ArtifactKindImage}}

	first, firstTargets, err := createReleaseRunTx(t, reg, keyedReleaseRun("wf-key", "k1"), targets)
	if err != nil {
		t.Fatalf("first CreateReleaseRun: %v", err)
	}
	if first.IdempotencyKey != "k1" {
		t.Fatalf("IdempotencyKey = %q, want k1", first.IdempotencyKey)
	}
	if _, _, err := createReleaseRunTx(t, reg, keyedReleaseRun("wf-key", "k1"), targets); !errors.Is(err, repository.ErrIdempotencyKeyExists) {
		t.Fatalf("in-flight duplicate key: got %v, want ErrIdempotencyKeyExists", err)
	}

	for _, s := range []repository.ReleaseRunTargetState{repository.ReleaseRunTargetStateBuilding, repository.ReleaseRunTargetStateFailed} {
		if err := reg.ReleaseRuns().UpdateTargetState(context.Background(), firstTargets[0].ReleaseRunTargetID, s, "", "x"); err != nil {
			t.Fatalf("UpdateTargetState(%s): %v", s, err)
		}
	}
	if _, _, err := createReleaseRunTx(t, reg, keyedReleaseRun("wf-key", "k1"), targets); !errors.Is(err, repository.ErrIdempotencyKeyExists) {
		t.Fatalf("terminal duplicate key: got %v, want ErrIdempotencyKeyExists", err)
	}

	got, err := reg.ReleaseRuns().GetReleaseRunByIdempotencyKey(context.Background(), "k1")
	if err != nil || got.ReleaseRunID != first.ReleaseRunID {
		t.Fatalf("GetReleaseRunByIdempotencyKey = %+v, %v; want %s", got, err, first.ReleaseRunID)
	}
	if _, err := reg.ReleaseRuns().GetReleaseRunByIdempotencyKey(context.Background(), "missing"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("unknown key: got %v, want ErrNotFound", err)
	}
	if n := countReleaseRuns(t, reg); n != 1 {
		t.Fatalf("release_run rows = %d, want 1", n)
	}
}

// keyCheckMissesOnce makes the first idempotency-key EXISTS check report
// the key unused, as if a same-key run committed right after that check.
type keyCheckMissesOnce struct {
	dbtx
	missed bool
}

type falseRow struct{}

func (falseRow) Scan(dest ...any) error {
	*dest[0].(*bool) = false
	return nil
}

func (k *keyCheckMissesOnce) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if !k.missed && strings.Contains(sql, "WHERE idempotency_key = $1") {
		k.missed = true
		return falseRow{}
	}
	return k.dbtx.QueryRow(ctx, sql, args...)
}

// A same-key run committed between the key check and the in-progress check
// is reported as ErrIdempotencyKeyExists, not the plain in-progress conflict.
func TestReleaseRun_IdempotencyKey_InProgressConflictReportsKey(t *testing.T) {
	reg, _ := newTestRegistry(t)
	targets := []repository.ReleaseRunTarget{{OwnerFullName: "acme-widget", Kind: repository.ArtifactKindImage}}
	if _, _, err := createReleaseRunTx(t, reg, keyedReleaseRun("wf-late", "k-late"), targets); err != nil {
		t.Fatalf("first CreateReleaseRun: %v", err)
	}

	ex := &keyCheckMissesOnce{dbtx: reg.pool}
	repo := &releaseRunRepo{ex: ex}
	_, _, err := repo.CreateReleaseRun(context.Background(), keyedReleaseRun("wf-late", "k-late"), targets)
	if !ex.missed {
		t.Fatalf("key check was never intercepted")
	}
	if !errors.Is(err, repository.ErrIdempotencyKeyExists) {
		t.Fatalf("got %v, want ErrIdempotencyKeyExists", err)
	}
	if n := countReleaseRuns(t, reg); n != 1 {
		t.Fatalf("release_run rows = %d, want 1", n)
	}
}

// Keyless runs store NULL and never collide with each other through the
// partial unique index.
func TestReleaseRun_IdempotencyKey_KeylessStoresNullAndNeverConflicts(t *testing.T) {
	reg, pool := newTestRegistry(t)
	for _, wf := range []string{"wf-nokey-1", "wf-nokey-2"} {
		run, _, err := createReleaseRunTx(t, reg, newReleaseRun(wf), []repository.ReleaseRunTarget{{OwnerFullName: wf, Kind: repository.ArtifactKindImage}})
		if err != nil {
			t.Fatalf("CreateReleaseRun(%s): %v", wf, err)
		}
		if run.IdempotencyKey != "" {
			t.Fatalf("keyless IdempotencyKey = %q", run.IdempotencyKey)
		}
	}
	var nulls int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM release_run WHERE idempotency_key IS NULL`).Scan(&nulls); err != nil || nulls != 2 {
		t.Fatalf("NULL-key rows = %d (err %v), want 2", nulls, err)
	}
}

// Concurrent same-key CreateReleaseRun calls: exactly one wins, every other
// call gets ErrIdempotencyKeyExists, never a unique-violation or a 2nd row.
func TestReleaseRun_IdempotencyKey_ConcurrentCreateOneRow(t *testing.T) {
	reg, _ := newTestRegistry(t)
	const callers = 8
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Distinct workflow ids keep the in-progress rule out of the way.
			wf := "wf-concurrent-" + string(rune('a'+i))
			_, _, errs[i] = createReleaseRunTx(t, reg, keyedReleaseRun(wf, "k-concurrent"),
				[]repository.ReleaseRunTarget{{OwnerFullName: wf, Kind: repository.ArtifactKindImage}})
		}(i)
	}
	wg.Wait()
	wins := 0
	for i, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, repository.ErrIdempotencyKeyExists):
		default:
			t.Fatalf("caller %d: %v; want nil or ErrIdempotencyKeyExists", i, err)
		}
	}
	if wins != 1 {
		t.Fatalf("successful creates = %d, want 1", wins)
	}
	if n := countReleaseRuns(t, reg); n != 1 {
		t.Fatalf("release_run rows = %d, want 1", n)
	}
}

// Concurrent same-key TriggerRelease calls against real Postgres: one run,
// and every caller gets that run's response.
func TestTriggerRelease_IdempotencyKey_ConcurrentHandlerOneRun(t *testing.T) {
	reg, _ := newTestRegistry(t)
	srv := handlers.NewReleaseServer(reg, nil, nil)
	key := "k-handler-concurrent"
	req := &pb.TriggerReleaseRequest{
		RequestedScope: "acme",
		IdempotencyKey: &key,
		Targets:        []*pb.ReleaseTargetInput{{OwnerFullName: "acme-widget", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE}},
	}

	const callers = 8
	resps := make([]*pb.TriggerReleaseResponse, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			resps[i], errs[i] = srv.TriggerRelease(authedCtx(), req)
		}(i)
	}
	close(start)
	wg.Wait()

	if n := countReleaseRuns(t, reg); n != 1 {
		t.Fatalf("release_run rows = %d, want 1", n)
	}
	var want string
	for i, err := range errs {
		if err != nil {
			t.Errorf("caller %d: %v; want the original run's response", i, err)
			continue
		}
		if want == "" {
			want = resps[i].GetReleaseRunId()
		}
		if resps[i].GetReleaseRunId() != want {
			t.Errorf("caller %d got run %s, want %s", i, resps[i].GetReleaseRunId(), want)
		}
	}
}

// TestMigration_ReleaseRunIdempotencyKey checks the idempotency_key column
// is absent before its migration, NULL on pre-existing rows at it, and that
// the partial unique index rejects a duplicate non-NULL key only.
func TestMigration_ReleaseRunIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)

	latest, err := runner.LatestVersion()
	if err != nil || latest == 0 {
		t.Fatalf("LatestVersion = %d, %v", latest, err)
	}
	const subject = 36
	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("Migrate(%d): %v", subject-1, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO release_run (triggered_by, requested_scope, temporal_workflow_id) VALUES ('t','s','wf-old')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT idempotency_key FROM release_run`); err == nil {
		t.Fatalf("idempotency_key column exists before migration %d", subject)
	}
	if err := runner.Migrate(subject); err != nil {
		t.Fatalf("Migrate(%d): %v", subject, err)
	}
	var key sql.NullString
	if err := sqlDB.QueryRowContext(ctx, `SELECT idempotency_key FROM release_run WHERE temporal_workflow_id='wf-old'`).Scan(&key); err != nil || key.Valid {
		t.Fatalf("idempotency_key = %v, err %v; want NULL", key, err)
	}
	insert := `INSERT INTO release_run (triggered_by, requested_scope, temporal_workflow_id, idempotency_key) VALUES ('t','s',$1,$2)`
	if _, err := sqlDB.ExecContext(ctx, insert, "wf-null", nil); err != nil {
		t.Fatalf("second NULL-key insert: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, insert, "wf-k1", "k1"); err != nil {
		t.Fatalf("keyed insert: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, insert, "wf-k1-dup", "k1"); err == nil {
		t.Fatalf("duplicate non-NULL key accepted; want unique violation")
	}

	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("down to %d: %v", subject-1, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT idempotency_key FROM release_run`); err == nil {
		t.Fatalf("idempotency_key column survived down migration")
	}
	if err := runner.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}
	version, _, err := runner.Version()
	if err != nil || version != latest {
		t.Fatalf("Version after Up = %d, %v; want %d", version, err, latest)
	}
}
