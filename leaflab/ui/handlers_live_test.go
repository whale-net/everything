package main

import (
	"bufio"
	"context"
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
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	frames := make(chan string, 16)
	go func() {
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
			frames <- frame.String()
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

func assertNoFormControls(t *testing.T, markup string) {
	t.Helper()
	for _, control := range []string{"<form", "<input", "<select", "<textarea", `id="add-chip"`, "rewire-chip-"} {
		assert.NotContains(t, markup, control)
	}
}

func TestBoardEvents_EventPushesStatusWithoutForms(t *testing.T) {
	for _, tab := range []string{"overview", "edit"} {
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

			frames := openStream(t, srv.URL+"/boards/7/events")
			assert.Contains(t, nextFrame(t, frames, 2*time.Second), "Rejected")
			fake.live.Store(true)
			assert.Contains(t, nextFrame(t, frames, 10*time.Second), ">Live<")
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
