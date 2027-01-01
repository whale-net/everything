package main

import (
	"context"
	"net/http"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const setupProposalTitle = "Proposed change · LeafLab"

// handleSetupProposalPage serves "GET /help/setup/changes/{id}": the
// proposing user's approval page for one stored setup-agent change.
func (app *App) handleSetupProposalPage(w http.ResponseWriter, r *http.Request) {
	info := htmxauth.GetUser(r.Context())
	proposalID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data := pages.SetupProposalPageData{
		Title: setupProposalTitle,
		User: &components.LayoutData{
			Title:         setupProposalTitle,
			User:          info,
			SetupHelp:     app.setupHelpOffered(),
			SupportNotice: app.supportNotice(r.Context()),
		},
	}
	resp, err := app.api.GetSetupChangeProposal(r.Context(), proposalID)
	if err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetSetupChangeProposal failed", "proposal_id", proposalID, "err", err)
		data.Error = "Could not load this change proposal. Try again."
		app.renderSetupProposal(w, r, data)
		return
	}
	data.Proposal = resp.GetProposal()
	data.Context = app.loadSetupProposalContext(r.Context(), data.Proposal)
	if settings, serr := app.api.GetSetupAgentSettings(r.Context()); serr == nil && !settings.GetSetupAgentChangesEnabled() {
		data.SettingOff = true
	}
	app.renderSetupProposal(w, r, data)
}

// handleApproveSetupProposal serves "POST /help/setup/changes/{id}/approve".
func (app *App) handleApproveSetupProposal(w http.ResponseWriter, r *http.Request) {
	app.decideSetupProposal(w, r, true)
}

// handleDeclineSetupProposal serves "POST /help/setup/changes/{id}/decline".
func (app *App) handleDeclineSetupProposal(w http.ResponseWriter, r *http.Request) {
	app.decideSetupProposal(w, r, false)
}

func (app *App) decideSetupProposal(w http.ResponseWriter, r *http.Request, approve bool) {
	proposalID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var callErr error
	if approve {
		_, callErr = app.api.ApproveSetupChange(r.Context(), proposalID)
	} else {
		_, callErr = app.api.DeclineSetupChange(r.Context(), proposalID)
	}
	if callErr != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, callErr) {
			return
		}
		if status.Code(callErr) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Info("setup change proposal decision failed",
			"proposal_id", proposalID, "approve", approve, "err", callErr)
	}
	http.Redirect(w, r, pages.SetupProposalPath(proposalID), http.StatusSeeOther)
}

// loadSetupProposalContext reads the current board and region state so the
// approval page can show old values beside the stored proposal's new values.
// A failed read leaves that value unknown instead of hiding the proposal.
func (app *App) loadSetupProposalContext(ctx context.Context, p *leaflabapipb.SetupChangeProposal) pages.SetupProposalContext {
	var out pages.SetupProposalContext
	if p == nil || app.api == nil {
		return out
	}
	if p.GetBoardId() != 0 {
		detail, err := app.api.GetBoardDetail(ctx, p.GetBoardId())
		if err == nil {
			out.Board = detail
		} else if status.Code(err) != codes.NotFound {
			app.log().Warn("GetBoardDetail for setup change proposal failed", "board_id", p.GetBoardId(), "err", err)
		}
	}
	if !setupProposalNeedsRegionNames(p) {
		return out
	}
	tree, err := app.api.GetRegionTree(ctx, 0)
	if err != nil {
		app.log().Warn("GetRegionTree for setup change proposal failed", "err", err)
		return out
	}
	out.RegionNames = map[int64]string{}
	collectSetupProposalRegionNames(tree.GetRegions(), out.RegionNames)
	return out
}

func setupProposalNeedsRegionNames(p *leaflabapipb.SetupChangeProposal) bool {
	switch p.GetChange().(type) {
	case *leaflabapipb.SetupChangeProposal_SetBoardLocation,
		*leaflabapipb.SetupChangeProposal_PlaceSensor:
		return true
	default:
		return false
	}
}

func collectSetupProposalRegionNames(nodes []*leaflabapipb.RegionTreeNode, names map[int64]string) {
	for _, n := range nodes {
		name := n.GetFullPath()
		if name == "" {
			name = n.GetName()
		}
		if name != "" {
			names[n.GetRegionId()] = name
		}
		collectSetupProposalRegionNames(n.GetChildren(), names)
	}
}

func (app *App) renderSetupProposal(w http.ResponseWriter, r *http.Request, data pages.SetupProposalPageData) {
	if err := RenderTempl(w, r, data.Title, pages.SetupProposalPage(data)); err != nil {
		app.log().Error("failed to render setup proposal page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// setupHelpPendingProposals lists the signed-in user's pending change
// proposals from LeafLab for the setup help page's links.
func (app *App) setupHelpPendingProposals(ctx context.Context) []pages.SetupHelpProposalLink {
	if app == nil || app.api == nil {
		return nil
	}
	resp, err := app.api.ListSetupChangeProposals(ctx)
	if err != nil {
		app.log().Warn("ListSetupChangeProposals failed", "err", err)
		return nil
	}
	var links []pages.SetupHelpProposalLink
	for _, p := range resp.GetProposals() {
		if p.GetState() != leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
			continue
		}
		links = append(links, pages.SetupHelpProposalLink{
			ProposalID: p.GetProposalId(),
			Label:      pages.SetupProposalKindLabel(p.GetKind()),
		})
	}
	return links
}
