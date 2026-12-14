package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
)

type fakeSweepStore struct {
	objs    []s3.ObjectInfo
	deleted []string
}

func (f *fakeSweepStore) ListObjects(context.Context, string) ([]s3.ObjectInfo, error) {
	return f.objs, nil
}
func (f *fakeSweepStore) Delete(_ context.Context, k string) error {
	f.deleted = append(f.deleted, k)
	return nil
}

func TestBlobSweeper_DeletesOnlyOldUncommitted(t *testing.T) {
	repo := fake.New()
	now := time.Now()
	committed := digestOf([]byte("c"))
	_ = repo.Artifacts().InsertBlob(context.Background(), repository.Blob{Digest: committed, SizeBytes: 1})
	key := func(d string) string { k, _ := repository.CASKey(d); return k }
	old := now.Add(-3 * time.Hour)
	st := &fakeSweepStore{objs: []s3.ObjectInfo{
		{Key: key(committed), LastModified: old},
		{Key: key(digestOf([]byte("orphan"))), LastModified: old},
		{Key: key(digestOf([]byte("fresh"))), LastModified: now.Add(-5 * time.Minute)},
		{Key: key(digestOf([]byte("grace"))), LastModified: now.Add(-65 * time.Minute)},
		{Key: "blobs/sha256/not-a-digest", LastModified: old},
	}}
	sw := &BlobSweeper{Repo: repo, Store: st, Now: func() time.Time { return now }}
	n, err := sw.SweepOnce(context.Background())
	if err != nil || n != 1 || len(st.deleted) != 1 || st.deleted[0] != key(digestOf([]byte("orphan"))) {
		t.Fatalf("n=%d err=%v deleted=%v", n, err, st.deleted)
	}
}
