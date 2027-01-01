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
		Filter:        filter,
		From:          timestamppb.New(end.Add(-periodFiguresWindow)),
		To:            timestamppb.New(end),
		Grouping:      leaflabapipb.Grouping_GROUPING_AVERAGE,
		WholePeriod:   true,
		IncludeShared: true,
	}
}

// buildSensorFiguresRequest asks for one whole-period figure per sensor of a
// board over the last 7 days.
func buildSensorFiguresRequest(boardID int64, now time.Time) *leaflabapipb.QueryReadingsRequest {
	req := buildPeriodFiguresRequest(&leaflabapipb.ReadingFilter{BoardIds: []int64{boardID}}, now)
	req.Grouping = leaflabapipb.Grouping_GROUPING_PER_SENSOR
	// The board page shows no location paths.
	req.OmitLocationPaths = true
	return req
}

// fetchPeriodFigures requests whole-period figures from leaflab-api for the
// given filter over the last 7 days. The UI never computes averages, highs,
// or lows itself.
func (app *App) fetchPeriodFigures(ctx context.Context, filter *leaflabapipb.ReadingFilter) (*leaflabapipb.QueryReadingsResponse, error) {
	return app.api.QueryReadings(ctx, buildPeriodFiguresRequest(filter, time.Now()))
}
