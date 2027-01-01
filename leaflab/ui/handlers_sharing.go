package main

import "net/http"

// handlers_sharing.go owns the web UI's board sharing surfaces: the
// both-directions sharing page at GET /sharing, and the POST targets that
// share an owned board view-only (POST /boards/{board_id}/share), withdraw a
// share the caller granted (POST /shares/{share_id}/withdraw) and remove a
// share the caller received (POST /shares/{share_id}/remove). All three write
// paths use the M15-04 RPCs ShareBoard and EndBoardShare, which the API
// refuses to credentials; this UI runs no ownership filtering of its own.

// handleSharing serves GET /sharing, listing shares granted to and by the
// signed-in user from ListShares.
func (app *App) handleSharing(w http.ResponseWriter, r *http.Request) {
	http.NotFound(w, r)
}

// handleShareBoard serves POST /boards/{board_id}/share, the owner's Share
// action on one board page.
func (app *App) handleShareBoard(w http.ResponseWriter, r *http.Request) {
	http.NotFound(w, r)
}

// handleWithdrawShare serves POST /shares/{share_id}/withdraw, the owner
// ending one share they granted.
func (app *App) handleWithdrawShare(w http.ResponseWriter, r *http.Request) {
	http.NotFound(w, r)
}

// handleRemoveShare serves POST /shares/{share_id}/remove, the recipient
// ending one share granted to them.
func (app *App) handleRemoveShare(w http.ResponseWriter, r *http.Request) {
	http.NotFound(w, r)
}
