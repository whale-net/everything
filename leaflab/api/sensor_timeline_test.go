package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/apitoken"
)

var timelineEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func timelineHour(h int) time.Time { return timelineEpoch.Add(time.Duration(h) * time.Hour) }

func timelineSpan(from int, to ...int) TimelineSpan {
	s := TimelineSpan{From: timelineHour(from)}
	if len(to) > 0 {
		end := timelineHour(to[0])
		s.To = &end
	}
	return s
}

// timelineText flattens periods to "name/mux-channel/region from-to".
func timelineText(periods []TimelinePeriod) []string {
	hour := func(t time.Time) int { return int(t.Sub(timelineEpoch).Hours()) }
	out := []string{}
	for _, p := range periods {
		s := p.Name + "/"
		for _, h := range p.Wiring.MuxPath {
			s += string(rune('0' + h.MuxChannel))
		}
		s += "/" + p.Region + " " + time.Duration(hour(p.From)).String()
		if p.To != nil {
			s += "-" + time.Duration(hour(*p.To)).String()
		}
		out = append(out, s)
	}
	return out
}

func timelineText1(name, channel, region string, from int, to ...int) string {
	s := name + "/" + channel + "/" + region + " " + time.Duration(from).String()
	if len(to) > 0 {
		s += "-" + time.Duration(to[0]).String()
	}
	return s
}

func timelineMux(channel uint32) TimelineWiring {
	return TimelineWiring{MuxPath: []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: channel}}}
}

func baseTimelineHistory() SensorHistory {
	return SensorHistory{
		RegisteredAt: timelineEpoch,
		Names:        []TimelineValue[string]{{timelineSpan(0), "a"}},
		Wiring:       []TimelineValue[TimelineWiring]{{timelineSpan(0), timelineMux(1)}},
	}
}

func TestDeriveSensorTimeline_EachChangeSplitsABar(t *testing.T) {
	h := baseTimelineHistory()
	h.Names = []TimelineValue[string]{{timelineSpan(0, 2), "a"}, {timelineSpan(2), "b"}}
	h.Wiring = []TimelineValue[TimelineWiring]{{timelineSpan(0, 4), timelineMux(1)}, {timelineSpan(4), timelineMux(2)}}
	h.Regions = []TimelineValue[TimelineRegion]{{timelineSpan(6, 8), TimelineRegion{RegionID: 1, Name: "bench"}}, {timelineSpan(8), TimelineRegion{RegionID: 2, Name: "shelf"}}}

	assert.Equal(t, []string{
		timelineText1("a", "1", "", 0, 2),
		timelineText1("b", "1", "", 2, 4),
		timelineText1("b", "2", "", 4, 6),
		timelineText1("b", "2", "bench", 6, 8),
		timelineText1("b", "2", "shelf", 8),
	}, timelineText(DeriveSensorTimeline(h, TimelinePeriod{}, nil)))
}

func TestDeriveSensorTimeline_RetirementAndMissingReportsAreGaps(t *testing.T) {
	h := baseTimelineHistory()
	// Two overlapping records of one absence, then a second one.
	h.Gaps = []TimelineSpan{timelineSpan(2, 4), timelineSpan(3, 5), timelineSpan(7, 8)}

	assert.Equal(t, []string{
		timelineText1("a", "1", "", 0, 2),
		timelineText1("a", "1", "", 5, 7),
		timelineText1("a", "1", "", 8),
	}, timelineText(DeriveSensorTimeline(h, TimelinePeriod{}, nil)))
}

func TestDeriveSensorTimeline_LastBarEndsWhenLastHeard(t *testing.T) {
	h := baseTimelineHistory()
	h.Names = []TimelineValue[string]{{timelineSpan(0, 9), "a"}, {timelineSpan(9), "renamed-later"}}
	h.Gaps = []TimelineSpan{timelineSpan(6)}
	lastHeard := timelineHour(5)

	assert.Equal(t, []string{timelineText1("a", "1", "", 0, 5)},
		timelineText(DeriveSensorTimeline(h, TimelinePeriod{}, &lastHeard)))
}

func TestDeriveSensorTimeline_WritesAMomentApartAreOneChange(t *testing.T) {
	h := baseTimelineHistory()
	at := timelineHour(2)
	later := at.Add(5 * time.Millisecond)
	h.Names = []TimelineValue[string]{
		{TimelineSpan{From: timelineEpoch, To: &at}, "a"},
		{TimelineSpan{From: at.Add(time.Millisecond)}, "b"},
	}
	h.Wiring = []TimelineValue[TimelineWiring]{
		{TimelineSpan{From: timelineEpoch, To: &later}, timelineMux(1)},
		{TimelineSpan{From: later}, timelineMux(2)},
	}

	got := DeriveSensorTimeline(h, TimelinePeriod{}, nil)
	require.Len(t, got, 2)
	assert.Equal(t, []string{timelineText1("a", "1", "", 0, 2), timelineText1("b", "2", "", 2)}, timelineText(got))
}

func TestDeriveSensorTimeline_NothingRecordedUsesTheCurrentValues(t *testing.T) {
	got := DeriveSensorTimeline(SensorHistory{RegisteredAt: timelineEpoch},
		TimelinePeriod{Name: "a", Wiring: timelineMux(3)}, nil)
	assert.Equal(t, []string{timelineText1("a", "3", "", 0)}, timelineText(got))
}

// No API token or agent credential reads the timeline, and the refusal does not
// verify it.
func TestGetBoardSensorTimeline_CredentialsRefused(t *testing.T) {
	store := &apiTokenFakeStore{origin: apitoken.OriginTokensPage}
	handler, reached := reachedHandler()
	_, err := selectiveUnaryInterceptor(jwtFailingAuth(t), store)(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/GetBoardSensorTimeline"}, handler)

	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	assert.False(t, *reached)
	assert.Zero(t, store.Verified())
}

func TestDeriveSensorTimelineStartsAtOwnershipWindow(t *testing.T) {
	h := baseTimelineHistory()
	h.Names = []TimelineValue[string]{{timelineSpan(0, 2), "a"}, {timelineSpan(2), "b"}}
	h.RegisteredAt = timelineSpan(3).From

	assert.Equal(t, []string{
		timelineText1("b", "1", "", 3),
	}, timelineText(DeriveSensorTimeline(h, TimelinePeriod{}, nil)))
}
