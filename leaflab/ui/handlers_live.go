package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxsse"
	"github.com/whale-net/everything/libs/go/rmq"
)

const (
	// liveHeartbeat re-renders open pages when no event arrives, so a change
	// still shows within 10 seconds without a broker.
	liveHeartbeat = 8 * time.Second
	// liveRenderTimeout bounds one delivery's API calls.
	liveRenderTimeout = 5 * time.Second
)

// idleTransport delivers nothing; it stands in when no broker is configured.
type idleTransport struct{}

func (idleTransport) BindExchange(string, []string) error        { return nil }
func (idleTransport) RegisterHandler(string, rmq.MessageHandler) {}
func (idleTransport) Start(context.Context) error                { return nil }
func (idleTransport) Close() error                               { return nil }

// newBoardEventsHub builds the hub over the board events exchange. The broker
// is dialled on first use and retried, so it never blocks startup. The
// returned func closes the broker connection.
func newBoardEventsHub(rabbitURL string, logger *slog.Logger) (*htmxsse.Hub, func() error) {
	var (
		mu     sync.Mutex
		conn   *rmq.Connection
		closed bool
	)
	attach := func(ctx context.Context) (htmxsse.Transport, error) {
		if rabbitURL == "" {
			return idleTransport{}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return nil, context.Canceled
		}
		if conn == nil {
			c, err := rmq.NewConnectionFromURL(rabbitURL)
			if err != nil {
				return nil, fmt.Errorf("board events broker: %w", err)
			}
			conn = c
		}
		return htmxsse.DefaultAttachFunc(sensorchange.EventsExchange, conn)(ctx)
	}
	if rabbitURL == "" {
		logger.Warn("RABBITMQ_URL is unset: open board pages update on the heartbeat only")
	}

	config := htmxsse.DefaultConfig()
	config.ExchangeName = sensorchange.EventsExchange
	config.HeartbeatInterval = liveHeartbeat

	return htmxsse.NewHub(attach, config), func() error {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		if conn == nil {
			return nil
		}
		return conn.Close()
	}
}

// handleBoardEvents streams a board page's status region: on connect, on every
// board event and on the heartbeat. ?tab= picks the view's region.
func (app *App) handleBoardEvents(w http.ResponseWriter, r *http.Request) {
	boardID, err := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if err != nil || app.liveHub == nil {
		http.NotFound(w, r)
		return
	}
	tab := pages.TabOverview
	switch pages.BoardTab(r.URL.Query().Get("tab")) {
	case pages.TabEdit:
		tab = pages.TabEdit
	case pages.TabSensorHistory:
		tab = pages.TabSensorHistory
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if done := app.streamsDone; done != nil {
		go func() {
			select {
			case <-done:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	r = r.WithContext(ctx)

	// A board the caller cannot see is not-found and no stream opens; a
	// shared board opens the overview only.
	detail, err := app.loadBoardForStream(r, cancel, boardID)
	if err != nil {
		if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("board stream: GetBoardDetail failed", "board_id", boardID, "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	// View-only views stream nothing to a shared recipient; a household member
	// helping run the board streams the edit and sensor-change views too.
	if !boardCanChange(detail) {
		tab = pages.TabOverview
	}

	fragment := func(r *http.Request, _ string) ([]byte, error) {
		return app.renderBoardLive(r, cancel, boardID, tab)
	}
	htmxsse.Handler(app.liveHub, []string{sensorchange.BoardEventTopic(boardID)}, fragment)(w, r)
}

// handleSupportViewBoardEvents streams a board page's status region under a
// support access at GET /support/{access_id}/boards/{board_id}/events. Every
// delivery attaches the support-access metadata alongside the reacquired token.
func (app *App) handleSupportViewBoardEvents(w http.ResponseWriter, r *http.Request) {
	r, _, ok := app.supportViewRequest(w, r)
	if !ok {
		return
	}
	app.handleBoardEvents(w, r)
}

// loadBoardForStream reads the board as the caller, so NotFound means the
// caller cannot see it.
func (app *App) loadBoardForStream(r *http.Request, cancel context.CancelFunc, boardID int64) (*leaflabapipb.GetBoardDetailResponse, error) {
	ctx, err := app.reacquireGRPCContext(r, cancel)
	if err != nil {
		return nil, err
	}
	ctx, done := context.WithTimeout(ctx, liveRenderTimeout)
	defer done()
	return app.api.GetBoardDetail(ctx, boardID)
}

// endStreamOnNotFound ends the stream when a load reports the board is no
// longer the caller's, and returns err unchanged.
func endStreamOnNotFound(err error, cancel context.CancelFunc) error {
	if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
		cancel()
	}
	return err
}

// renderBoardLive renders one delivery. Any failed load is an error, which
// leaves what the page already shows in place. A NotFound from any load means
// the caller lost the board, so the stream ends and no fragment is sent.
func (app *App) renderBoardLive(r *http.Request, cancel context.CancelFunc, boardID int64, tab pages.BoardTab) ([]byte, error) {
	ctx, err := app.reacquireGRPCContext(r, cancel)
	if err != nil {
		return nil, err
	}
	ctx, done := context.WithTimeout(ctx, liveRenderTimeout)
	defer done()

	detail, err := app.api.GetBoardDetail(ctx, boardID)
	if err != nil {
		return nil, endStreamOnNotFound(err, cancel)
	}
	if !boardCanChange(detail) {
		tab = pages.TabOverview
	}
	page := pages.BoardPageData{Tab: tab, Detail: detail, ShowAll: showAllSensors(r)}
	if sv := supportViewFromContext(r.Context()); sv != nil {
		page.SupportPrefix = sv.Prefix
		page.SupportView = true
	}
	var wg sync.WaitGroup
	switch tab {
	case pages.TabOverview:
		app.loadTimeZone(ctx, &wg, &page)
		wg.Go(func() {
			page.Figures, page.FiguresErr = app.api.QueryReadings(ctx, buildSensorFiguresRequest(boardID, time.Now()))
		})
	case pages.TabSensorHistory:
		app.loadSensorChanges(ctx, &wg, &page, boardID)
		wg.Go(func() {
			page.Wiring, page.WiringErr = app.loadWiringHistory(ctx, detail.GetSensors())
		})
	default:
		app.loadSensorChanges(ctx, &wg, &page, boardID)
	}
	wg.Wait()
	for _, loadErr := range []error{page.ChangesErr, page.FiguresErr, page.WiringErr} {
		if loadErr != nil {
			return nil, endStreamOnNotFound(loadErr, cancel)
		}
	}

	var buf bytes.Buffer
	if err := pages.BoardLive(page).Render(ctx, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
