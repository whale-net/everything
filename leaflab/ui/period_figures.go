package main

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const periodFiguresWindow = 7 * 24 * time.Hour

// buildPeriodFiguresRequest builds the whole-period QueryReadings request
// for the last 7 days ending at now.
func buildPeriodFiguresRequest(filter *leaflabapipb.ReadingFilter, now time.Time) *leaflabapipb.QueryReadingsRequest {
	end := now.UTC()
	return &leaflabapipb.QueryReadingsRequest{
		Filter:      filter,
		From:        timestamppb.New(end.Add(-periodFiguresWindow)),
		To:          timestamppb.New(end),
		Grouping:    leaflabapipb.Grouping_GROUPING_AVERAGE,
		WholePeriod: true,
	}
}

// fetchPeriodFigures requests whole-period figures from leaflab-api for the
// given filter over the last 7 days. The UI never computes averages, highs,
// or lows itself.
func (app *App) fetchPeriodFigures(ctx context.Context, filter *leaflabapipb.ReadingFilter) (*leaflabapipb.QueryReadingsResponse, error) {
	return app.api.QueryReadings(ctx, buildPeriodFiguresRequest(filter, time.Now()))
}
