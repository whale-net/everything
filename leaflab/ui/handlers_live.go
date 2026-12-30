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
	if pages.BoardTab(r.URL.Query().Get("tab")) == pages.TabEdit {
		tab = pages.TabEdit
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

	fragment := func(r *http.Request, _ string) ([]byte, error) {
		return app.renderBoardLive(r, cancel, boardID, tab)
	}
	htmxsse.Handler(app.liveHub, []string{sensorchange.BoardEventTopic(boardID)}, fragment)(w, r)
}

// renderBoardLive renders one delivery. Any failed load is an error, which
// leaves what the page already shows in place.
func (app *App) renderBoardLive(r *http.Request, cancel context.CancelFunc, boardID int64, tab pages.BoardTab) ([]byte, error) {
	ctx, err := app.auth.ReacquireGRPCContext(r, cancel)
	if err != nil {
		return nil, err
	}
	ctx, done := context.WithTimeout(ctx, liveRenderTimeout)
	defer done()

	detail, err := app.api.GetBoardDetail(ctx, boardID)
	if err != nil {
		return nil, err
	}
	page := pages.BoardPageData{Tab: tab, Detail: detail, ShowAll: showAllSensors(r)}
	var wg sync.WaitGroup
	app.loadSensorChanges(ctx, &wg, &page, boardID)
	if tab == pages.TabOverview {
		wg.Go(func() {
			page.Figures, page.FiguresErr = app.api.QueryReadings(ctx, buildSensorFiguresRequest(boardID, time.Now()))
		})
		wg.Go(func() {
			page.Wiring, page.WiringErr = app.loadWiringHistory(ctx, detail.GetSensors())
		})
	}
	wg.Wait()
	for _, loadErr := range []error{page.ChangesErr, page.FiguresErr, page.WiringErr} {
		if loadErr != nil {
			return nil, loadErr
		}
	}

	var buf bytes.Buffer
	if err := pages.BoardLive(page).Render(ctx, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
