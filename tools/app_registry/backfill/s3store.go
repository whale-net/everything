package backfill

import (
	"context"

	"github.com/whale-net/everything/libs/go/s3"
)

// S3Store adapts libs/go/s3.Client to ObjectStore.
type S3Store struct{ Client *s3.Client }

func (s S3Store) List(ctx context.Context, prefix string) ([]string, error) {
	return s.Client.List(ctx, prefix)
}

func (s S3Store) Download(ctx context.Context, key string) ([]byte, error) {
	return s.Client.Download(ctx, key)
}

func (S3Store) IsNotFound(err error) bool { return s3.IsNoSuchKey(err) }

// Upload writes data to key (CAS copy target).
func (s S3Store) Upload(ctx context.Context, key string, data []byte) error {
	_, err := s.Client.Upload(ctx, key, data, nil)
	return err
}
