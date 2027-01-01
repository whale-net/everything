package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"golang.org/x/net/html"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/rmq"
)

// liveFake is chipPageFake whose change turns live once the board answers.
type liveFake struct {
	*chipPageFake
	live atomic.Bool
}

func (f *liveFake) ListSensorChanges(ctx context.Context, in *leaflabapipb.ListSensorChangesRequest, opts ...grpc.CallOption) (*leaflabapipb.ListSensorChangesResponse, error) {
	resp, err := f.chipPageFake.ListSensorChanges(ctx, in, opts...)
	if f.live.Load() {
		resp.Changes[0].Status = leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_LIVE
		resp.Changes[0].RejectionReason = ""
	}
	return resp, err
}

// boardEventsFake is the broker side of the hub.
type boardEventsFake struct {
	idleTransport
	handler chan rmq.MessageHandler
}

func (f boardEventsFake) RegisterHandler(_ string, h rmq.MessageHandler) { f.handler <- h }

func newLiveServer(t *testing.T, api leaflabapipb.LeafLabAPIClient, hub *htmxsse.Hub) *httptest.Server {
	t.Helper()
	auth, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode: htmxauth.AuthModeNone, SessionSecret: "test-secret", SessionName: "leaflab-ui-test",
	})
	require.NoError(t, err)
	app := &App{config: &Config{AuthMode: "none"}, auth: auth, api: &LeafLabClient{api: api}, liveHub: hub}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	// The same wrapper as main, with a write timeout the stream must outlive.
	srv := httptest.NewUnstartedServer(otelhttp.NewHandler(mux, "test"))
	srv.Config.WriteTimeout = 500 * time.Millisecond
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		hub.Close() //nolint:errcheck
	})
	return srv
}

// openStream connects to a board's event stream and returns its frames.
func openStream(t *testing.T, url string) <-chan string {
	t.Helper()
	return openStreamFrom(t, context.Background(), url, "")
}

// openStreamFrom connects as a browser reconnecting after lastEventID would.
func openStreamFrom(t *testing.T, parent context.Context, url, lastEventID string) <-chan string {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	frames := make(chan string, 16)
	go func() {
		defer close(frames)
		defer resp.Body.Close()
		r := bufio.NewReader(resp.Body)
		var frame strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if line != "\n" {
				frame.WriteString(line)
				continue
			}
			frames <- strings.TrimPrefix(frame.String(), fmt.Sprintf("retry: %d\n", htmxsse.DefaultConfig().AdvertisedRetryInterval.Milliseconds()))
			frame.Reset()
		}
	}()
	return frames
}

func nextFrame(t *testing.T, frames <-chan string, within time.Duration) string {
	t.Helper()
	select {
	case f := <-frames:
		return f
	case <-time.After(within):
		t.Fatalf("no frame within %v", within)
		return ""
	}
}

// drainUntilStreamEnds returns the frames sent before the stream closed, and
// fails if it is still open after within.
func drainUntilStreamEnds(t *testing.T, frames <-chan string, within time.Duration) []string {
	t.Helper()
	timeout := time.After(within)
	var got []string
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				return got
			}
			got = append(got, f)
		case <-timeout:
			t.Fatalf("stream still open after %v", within)
			return got
		}
	}
}

// revocableBoardFake is a board the caller owns until revoked; after that every
// read answers NotFound, as the API does for a board the caller does not own.
type revocableBoardFake struct {
	*chipPageFake
	revoked atomic.Bool
}

func (f *revocableBoardFake) GetBoardDetail(ctx context.Context, in *leaflabapipb.GetBoardDetailRequest, opts ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	if f.revoked.Load() {
		return nil, status.Error(codes.NotFound, "board not found")
	}
	return f.chipPageFake.GetBoardDetail(ctx, in, opts...)
}

// A board the caller does not own answers NotFound and no stream opens.
func TestBoardEvents_NonOwnerGetsNotFoundAndNoStream(t *testing.T) {
	fake := &revocableBoardFake{chipPageFake: newChipPageFake(true)}
	fake.revoked.Store(true)
	var attached atomic.Int32
	hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) {
		attached.Add(1)
		return idleTransport{}, nil
	}, htmxsse.DefaultConfig())
	srv := newLiveServer(t, fake, hub)

	resp, err := http.Get(srv.URL + "/boards/7/events")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.NotEqual(t, "text/event-stream", resp.Header.Get("Content-Type"))
	assert.Zero(t, attached.Load())
}

// Once the caller loses the board, an open stream sends nothing more and closes.
func TestBoardEvents_OwnershipRemovedEndsOpenStream(t *testing.T) {
	fake := &revocableBoardFake{chipPageFake: newChipPageFake(true)}
	transport := boardEventsFake{handler: make(chan rmq.MessageHandler, 1)}
	hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) { return transport, nil }, htmxsse.DefaultConfig())
	srv := newLiveServer(t, fake, hub)

	frames := openStream(t, srv.URL+"/boards/7/events")
	assert.Contains(t, nextFrame(t, frames, 2*time.Second), "canopy-temp")
	deliver := <-transport.handler

	fake.revoked.Store(true)
	_ = deliver(context.Background(), rmq.Message{RoutingKey: sensorchange.BoardEventTopic(7)})

	for _, f := range drainUntilStreamEnds(t, frames, 2*time.Second) {
		assert.NotContains(t, f, "canopy-temp")
	}
}

func assertNoFormControls(t *testing.T, markup string) {
	t.Helper()
	for _, control := range []string{"<form", "<input", "<select", "<textarea", `id="add-chip"`, "rewire-chip-"} {
		assert.NotContains(t, markup, control)
	}
}

func TestBoardEvents_EventPushesStatusWithoutForms(t *testing.T) {
	for _, tab := range []string{"sensor-history", "edit"} {
		t.Run(tab, func(t *testing.T) {
			fake := &liveFake{chipPageFake: newChipPageFake(true)}
			transport := boardEventsFake{handler: make(chan rmq.MessageHandler, 1)}
			hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) { return transport, nil }, htmxsse.DefaultConfig())
			srv := newLiveServer(t, fake, hub)

			frames := openStream(t, srv.URL+"/boards/7/events?tab="+tab)
			first := nextFrame(t, frames, 2*time.Second)
			assert.Contains(t, first, "Rejected")
			assert.Contains(t, first, `hx-target="[data-sse-topic~='board.7']"`)
			assertNoFormControls(t, first)

			deliver := <-transport.handler
			time.Sleep(time.Second) // past the server's write timeout
			fake.live.Store(true)
			require.NoError(t, deliver(context.Background(), rmq.Message{RoutingKey: sensorchange.BoardEventTopic(7)}))

			// Shorter than the heartbeat, so only the event can have sent it.
			pushed := nextFrame(t, frames, 2*time.Second)
			assert.Contains(t, pushed, ">Live<")
			assert.NotContains(t, pushed, "Rejected")
			assert.Contains(t, pushed, "canopy-temp")
			assertNoFormControls(t, pushed)
		})
	}
}

// With no broker, or one that cannot be reached, the stream still serves and
// the heartbeat delivers changes inside the deadline.
func TestBoardEvents_WithoutBrokerStillUpdates(t *testing.T) {
	for name, url := range map[string]string{"unset": "", "unreachable": "amqp://127.0.0.1:1/"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &liveFake{chipPageFake: newChipPageFake(true)}
			hub, closeBroker := newBoardEventsHub(url, slog.New(slog.NewTextHandler(io.Discard, nil)))
			t.Cleanup(func() { closeBroker() }) //nolint:errcheck
			srv := newLiveServer(t, fake, hub)

			frames := openStream(t, srv.URL+"/boards/7/events?tab=sensor-history")
			assert.Contains(t, nextFrame(t, frames, 2*time.Second), "Rejected")
			fake.live.Store(true)
			assert.Contains(t, nextFrame(t, frames, 10*time.Second), ">Live<")
		})
	}
}

// reportingFake is a board that gains a sensor when stage reaches
// stageReported and gets that sensor's first reading at stageRead.
type reportingFake struct {
	*chipPageFake
	stage atomic.Int32
}

const (
	stageReported int32 = iota + 1
	stageRead
)

func (f *reportingFake) GetBoardDetail(ctx context.Context, in *leaflabapipb.GetBoardDetailRequest, opts ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	resp, err := f.chipPageFake.GetBoardDetail(ctx, in, opts...)
	stage := f.stage.Load()
	if err != nil || stage < stageReported {
		return resp, err
	}
	out := proto.Clone(resp).(*leaflabapipb.GetBoardDetailResponse)
	added := &leaflabapipb.SensorDetail{
		SensorId: 11, SensorName: "root-temp", Unit: "degC",
		ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
	}
	if stage >= stageRead {
		added.ReportingState = leaflabapipb.ReportingState_REPORTING_STATE_REPORTING
		added.LatestReading = &leaflabapipb.LatestReading{Value: 21.625, Valid: true, RecordedAt: timestamppb.Now()}
	}
	out.Sensors = append(out.Sensors, added)
	return out, nil
}

// A new sensor report and that sensor's first reading each reach the open
// page inside the deadline.
func TestBoardEvents_SensorReportThenFirstReading(t *testing.T) {
	const addedSensor = `<h3 class="font-medium break-words">root-temp</h3>`
	fake := &reportingFake{chipPageFake: newChipPageFake(true)}
	transport := boardEventsFake{handler: make(chan rmq.MessageHandler, 1)}
	hub := htmxsse.NewHub(func(context.Context) (htmxsse.Transport, error) { return transport, nil }, htmxsse.DefaultConfig())
	srv := newLiveServer(t, fake, hub)

	frames := openStream(t, srv.URL+"/boards/7/events")
	first := nextFrame(t, frames, 2*time.Second)
	assert.NotContains(t, first, addedSensor)
	deliver := <-transport.handler
	event := rmq.Message{RoutingKey: sensorchange.BoardEventTopic(7)}

	fake.stage.Store(stageReported)
	require.NoError(t, deliver(context.Background(), event))
	reported := nextFrame(t, frames, 2*time.Second)
	assert.Contains(t, reported, addedSensor)
	assert.NotContains(t, reported, "21.63")

	fake.stage.Store(stageRead)
	require.NoError(t, deliver(context.Background(), event))
	assert.Contains(t, nextFrame(t, frames, 2*time.Second), "21.63 degC")
}

// A viewer who was disconnected when the change landed gets it on reconnect,
// without waiting for an event or the heartbeat.
func TestBoardEvents_ReconnectCatchesUp(t *testing.T) {
	fake := &liveFake{chipPageFake: newChipPageFake(true)}
	hub, closeBroker := newBoardEventsHub("", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { closeBroker() }) //nolint:errcheck
	srv := newLiveServer(t, fake, hub)
	url := srv.URL + "/boards/7/events?tab=sensor-history"

	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	first := nextFrame(t, openStreamFrom(t, ctx, url, ""), 2*time.Second)
	id, _, ok := strings.Cut(strings.TrimPrefix(first, "id: "), "\n")
	require.True(t, ok)
	require.NotEmpty(t, id)
	disconnect()

	fake.live.Store(true)

	caughtUp := nextFrame(t, openStreamFrom(t, context.Background(), url, id), 2*time.Second)
	assert.Contains(t, caughtUp, ">Live<")
	assert.NotContains(t, caughtUp, "Rejected")
}

// Overview's stream carries no change or wiring content, and a non-owner's
// sensor-history stream falls back to the overview.
func TestBoardEvents_OverviewAndNonOwnerStreamsOmitSensorChanges(t *testing.T) {
	for name, tc := range map[string]struct {
		owned bool
		url   string
	}{
		"overview":          {owned: true, url: "/boards/7/events?tab=overview"},
		"non-owner history": {owned: false, url: "/boards/7/events?tab=sensor-history"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &liveFake{chipPageFake: newChipPageFake(tc.owned)}
			hub, closeBroker := newBoardEventsHub("", slog.New(slog.NewTextHandler(io.Discard, nil)))
			t.Cleanup(func() { closeBroker() }) //nolint:errcheck
			srv := newLiveServer(t, fake, hub)

			first := nextFrame(t, openStream(t, srv.URL+tc.url), 2*time.Second)
			assert.Contains(t, first, "canopy-temp")
			assert.NotContains(t, first, "Rejected")
			assert.NotContains(t, first, "Wiring history")
			assert.NotContains(t, first, `id="sensor-changes"`)
		})
	}
}

// The page keeps every form outside the region pushed updates replace.
func TestBoardPage_FormsSitOutsideTheLiveRegion(t *testing.T) {
	for _, tab := range []string{"overview", "edit"} {
		doc, err := html.Parse(strings.NewReader(chipBoardPage(t, newChipPageFake(true), tab)))
		require.NoError(t, err)

		var regions, formsInside, formsOutside, connects int
		var walk func(n *html.Node, live bool)
		walk = func(n *html.Node, live bool) {
			for _, a := range n.Attr {
				switch a.Key {
				case "data-sse-topic":
					regions++
					live = true
					assert.Equal(t, "board.7", a.Val)
				case "hx-sse:connect":
					connects++
					assert.Equal(t, "/boards/7/events?tab="+tab, a.Val)
				}
			}
			if n.Type == html.ElementNode && (n.Data == "form" || n.Data == "input" || n.Data == "select") {
				if live {
					formsInside++
				} else {
					formsOutside++
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, live)
			}
		}
		walk(doc, false)

		assert.Equal(t, 1, regions, tab)
		assert.Equal(t, 1, connects, tab)
		assert.Zero(t, formsInside, tab)
		if tab == "edit" {
			assert.NotZero(t, formsOutside)
		}
	}
}
