//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/tools/app_registry/migrate/schema"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func seedFirmware(t *testing.T, reg *Registry, pool interface{}, appID string, build int64, buildRun string, buildID string) string {
	t.Helper()
	art, _, err := recordArtifactTx(t, reg, repository.Artifact{
		Kind: repository.ArtifactKindFirmware, AppID: appID, Repository: "s3://fw/x",
		Version: fmt.Sprintf("b%d", build), Digest: fmt.Sprintf("%064x", build), BuildID: buildID,
	}, nil)
	if err != nil {
		t.Fatalf("record firmware %d: %v", build, err)
	}
	if err := reg.Artifacts().InsertFirmwareProvenance(context.Background(), repository.FirmwareProvenance{
		ArtifactID: art.ArtifactID, AppID: appID, BuildNumber: build, GitCommit: "c", SignatureDigest: "s",
		KeySlotID: "k", Channel: "stable", HardwareTarget: "esp32", ImageSize: 1,
		ImageSHA256: fmt.Sprintf("%064x", build), StorageBucket: "b", StorageKey: fmt.Sprintf("k/%d", build),
	}); err != nil {
		t.Fatalf("provenance %d: %v", build, err)
	}
	return art.ArtifactID
}

func TestFirmwarePromotion_RatchetLockAck(t *testing.T) {
	reg, pool := newTestRegistry(t)
	ctx := context.Background()
	appID := seedApp(t, pool, "leaflab", "fwp", "none")
	prod, err := reg.Environments().Get(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	devID := devEnvironmentID(t, reg)
	const key = "firmware:leaflab-fwp"

	art := map[int64]string{}
	for _, b := range []int64{4, 5, 9} {
		art[b] = seedFirmware(t, reg, pool, appID, b, "", seedBuild(t, pool, "run-"+uuid.NewString()))
	}
	if _, ok, err := reg.Promotions().MaxProdPromotedBuild(ctx, key); err != nil || ok {
		t.Fatalf("empty: ok=%v err=%v", ok, err)
	}
	promote := func(envID string, b int64) {
		if _, _, err := promoteTx(t, reg, repository.Promotion{EnvironmentID: envID, TargetKey: key, ArtifactID: art[b]}); err != nil {
			t.Fatalf("promote b%d: %v", b, err)
		}
	}
	promote(prod.EnvironmentID, 9)
	promote(prod.EnvironmentID, 5) // closes the b9 row
	promote(devID, 9)
	if got, ok, err := reg.Promotions().MaxProdPromotedBuild(ctx, key); err != nil || !ok || got != 9 {
		t.Fatalf("max = %d %v %v; want 9 from closed row", got, ok, err)
	}
	if _, ok, _ := reg.Promotions().MaxProdPromotedBuild(ctx, "firmware:other"); ok {
		t.Fatal("other key must be empty")
	}

	// Ack persistence.
	cur, err := reg.Promotions().GetCurrent(ctx, prod.EnvironmentID, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Promotions().RecordEvent(ctx, repository.PromotionEvent{
		PromotionID: cur.PromotionID, Action: repository.PromotionAction("promote"), Actor: "alice",
		AcknowledgeAntiRollback: true, AcknowledgedBy: "alice",
	}); err != nil {
		t.Fatalf("record event: %v", err)
	}
	evs, _, err := reg.Promotions().ListEvents(ctx, repository.PromotionEventListFilter{PromotionID: cur.PromotionID}, 10, "")
	if err != nil || len(evs) != 1 || !evs[0].AcknowledgeAntiRollback || evs[0].AcknowledgedBy != "alice" {
		t.Fatalf("events = %+v, %v", evs, err)
	}

	// Serialization: second tx blocks on the lock until the first commits.
	held := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = reg.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
			if err := r.Promotions().LockTargetKey(ctx, key); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	acquired := make(chan struct{})
	go func() {
		_ = reg.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
			err := r.Promotions().LockTargetKey(ctx, key)
			close(acquired)
			return err
		})
	}()
	select {
	case <-acquired:
		t.Fatal("second lock acquired while first held")
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("second lock never acquired after release")
	}
	wg.Wait()
}

// TestMigration_PromotionEventRollbackAck checks the ack columns appear at the
// subject migration with defaults, and that up/down/up is clean.
func TestMigration_PromotionEventRollbackAck(t *testing.T) {
	ctx := context.Background()
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	if latest, err := runner.LatestVersion(); err != nil || latest == 0 {
		t.Fatalf("LatestVersion = %d, %v", latest, err)
	}
	const subject = 35
	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT acknowledge_anti_rollback FROM promotion_event`); err == nil {
		t.Fatal("column exists before migration")
	}
	if err := runner.Migrate(subject); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `SELECT acknowledge_anti_rollback, acknowledged_by FROM promotion_event`); err != nil {
		t.Fatalf("columns missing: %v", err)
	}
	if err := runner.Migrate(subject - 1); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := runner.Up(); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
