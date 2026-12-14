package main

import (
	"context"
	"time"

	"github.com/whale-net/everything/libs/go/s3"
)

// OfferURLTTL is how long a download URL handed to a board stays valid.
const OfferURLTTL = 15 * time.Minute

// URLSigner turns a durable storage location into a short-lived download URL.
type URLSigner interface {
	SignURL(ctx context.Context, location string, ttl time.Duration) (string, error)
}

// PassthroughURLSigner returns the location unchanged; for locations that are
// already fetchable URLs (local dev).
type PassthroughURLSigner struct{}

func (PassthroughURLSigner) SignURL(_ context.Context, location string, _ time.Duration) (string, error) {
	return location, nil
}

// S3URLSigner presigns a GET for the location as an object key, using the
// public endpoint because boards are external.
type S3URLSigner struct{ Client *s3.Client }

func (s S3URLSigner) SignURL(ctx context.Context, location string, ttl time.Duration) (string, error) {
	return s.Client.PresignPublicGetURL(ctx, location, ttl)
}
