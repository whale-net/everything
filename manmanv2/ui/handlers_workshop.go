package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// WorkshopSearchPageData holds data for workshop search page
type WorkshopSearchPageData struct {
	Title          string
	Active         string
	User           *htmxauth.UserInfo
	Games          []*manmanpb.Game
	Addons         []*manmanpb.WorkshopAddon
	Libraries      []*manmanpb.WorkshopLibrary
	Servers        []*manmanpb.Server
	SelectedServer *manmanpb.Server
	Query          string
	GameID         int64
	TypeFilter     string
}

// WorkshopAddonDetailPageData holds data for addon detail page
type WorkshopAddonDetailPageData struct {
	Title               string
	Active              string
	User                *htmxauth.UserInfo
	Addon               *manmanpb.WorkshopAddon
	Game                *manmanpb.Game
	Games               []*manmanpb.Game
	ContainingLibraries []*manmanpb.WorkshopLibrary
	AvailableLibraries  []*manmanpb.WorkshopLibrary
	Servers             []*manmanpb.Server
	SelectedServer      *manmanpb.Server
}

// WorkshopLibraryDetailPageData holds data for library detail page
type WorkshopLibraryDetailPageData struct {
	Title              string
	Active             string
	User               *htmxauth.UserInfo
	Library            *manmanpb.WorkshopLibrary
	Game               *manmanpb.Game
	Games              []*manmanpb.Game
	Addons             []*manmanpb.WorkshopAddon
	AvailableAddons    []*manmanpb.WorkshopAddon
	ChildLibraries     []*manmanpb.WorkshopLibrary
	AvailableLibraries []*manmanpb.WorkshopLibrary
	Presets            []*manmanpb.GameAddonPathPreset
	Servers            []*manmanpb.Server
	SelectedServer     *manmanpb.Server
}

// WorkshopInstallationsPageData holds data for installations page
type WorkshopInstallationsPageData struct {
	Title              string
	Active             string
	User               *htmxauth.UserInfo
	Config             *manmanpb.GameConfig
	Installations      []*manmanpb.WorkshopInstallation
	AvailableLibraries []*manmanpb.WorkshopLibrary
}

// Note: handleWorkshopLibrary (the "/workshop/library" page's own handler,
// pages.WorkshopLibraryPageData/pages.WorkshopLibrary) retired along with
// pages/workshop_library.templ by task #2372 (M6 navigation/disposition,
// FR16) -- "/workshop/library" now redirects to "/workshop"
// (handlers_navigation_redirects.go), which fully absorbed this page's
// functionality (task #2362).

// handleWorkshopSearch answers the Add addons card's Search tab: the game's
// catalogued addons not yet in the library that match q. A plain GET (no
// htmx) lands on the library instead.
func (app *App) handleWorkshopSearch(w http.ResponseWriter, r *http.Request) {
	sel := workshopSelectionFrom(r)
	if !isHTMXRequest(r) {
		http.Redirect(w, r, pages.WorkshopLibraryURL(sel.GameID, sel.LibraryID), http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	lib, err := app.grpc.GetLibrary(ctx, sel.LibraryID)
	if err != nil {
		log.Printf("Error fetching library %d for workshop search: %v", sel.LibraryID, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "search addons"))
		return
	}
	gameAddons, err := app.grpc.ListWorkshopAddons(ctx, 0, 200, lib.GameId)
	if err != nil {
		log.Printf("Error listing addons for game %d: %v", lib.GameId, err)
		writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, "search addons"))
		return
	}
	inLibrary, err := app.grpc.GetLibraryAddons(ctx, lib.LibraryId)
	if err != nil {
		log.Printf("Error fetching addons for library %d: %v", lib.LibraryId, err)
	}
	results := workshopSearchResults(lib.GameId, lib.LibraryId, r.FormValue("q"), gameAddons, inLibrary, time.Now())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.WorkshopSearchResults(results).Render(ctx, w); err != nil {
		log.Printf("Error rendering workshop search results: %v", err)
	}
}

// handleWorkshopAddonDetail renders one addon's page in the workspace shell.
func (app *App) handleWorkshopAddonDetail(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	addonID, err := strconv.ParseInt(r.URL.Query().Get("addon_id"), 10, 64)
	if err != nil {
		http.Error(w, "addon_id required", http.StatusBadRequest)
		return
	}
	data, err := app.loadWorkshopAddonDetail(r.Context(), addonID)
	if err != nil {
		log.Printf("Error fetching addon %d: %v", addonID, err)
		http.Error(w, "Failed to fetch addon", http.StatusInternalServerError)
		return
	}
	layoutData, err := app.buildTemplLayoutData(r, data.Addon.Name, "Workshop", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}
	data.Workspace = components.WorkspaceData{Layout: layoutData, Active: components.SectionWorkshop}
	if err := RenderTempl(w, r, data.Addon.Name, pages.WorkshopAddonDetail(data)); err != nil {
		log.Printf("Error rendering addon page: %v", err)
	}
}

// loadWorkshopAddonDetail gathers an addon, its game, the libraries that do
// and don't hold it, and its collection relationships.
func (app *App) loadWorkshopAddonDetail(ctx context.Context, addonID int64) (pages.WorkshopAddonDetailPageData, error) {
	addon, err := app.grpc.GetWorkshopAddon(ctx, addonID)
	if err != nil {
		return pages.WorkshopAddonDetailPageData{}, err
	}
	if addon.Name == "" {
		addon.Name = fmt.Sprintf("Addon %d", addonID)
	}
	data := pages.WorkshopAddonDetailPageData{Addon: addon, Now: time.Now()}

	games, err := app.grpc.ListGames(ctx)
	if err != nil {
		log.Printf("Error listing games for addon %d: %v", addonID, err)
	}
	for _, g := range games {
		if g.GameId == addon.GameId {
			data.Game = g
		}
	}

	libraries, err := app.grpc.ListLibraries(ctx, 200, 0, addon.GameId)
	if err != nil {
		log.Printf("Error listing libraries for addon %d: %v", addonID, err)
	}
	for _, lib := range libraries {
		libAddons, err := app.grpc.GetLibraryAddons(ctx, lib.LibraryId)
		if err != nil {
			log.Printf("Error fetching addons for library %d: %v", lib.LibraryId, err)
		}
		found := false
		for _, a := range libAddons {
			if a.AddonId == addonID {
				found = true
			}
		}
		if found {
			data.ContainingLibraries = append(data.ContainingLibraries, lib)
		} else {
			data.AvailableLibraries = append(data.AvailableLibraries, lib)
		}
	}

	if addon.IsCollection {
		if data.CollectionChildren, err = app.grpc.ListCollectionChildren(ctx, addonID); err != nil {
			log.Printf("Error fetching collection children of addon %d: %v", addonID, err)
		}
	}
	if addon.CollectionId != 0 {
		if data.ParentCollection, err = app.grpc.GetWorkshopAddon(ctx, addon.CollectionId); err != nil {
			log.Printf("Error fetching parent collection of addon %d: %v", addonID, err)
		}
	}
	return data, nil
}

// handleWorkshopInstallations retires the per-config installations page to
// the Installs tab; the old config_id param always carried a deployment id.
func (app *App) handleWorkshopInstallations(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("config_id"), 10, 64)
	if id == 0 {
		id, _ = strconv.ParseInt(r.URL.Query().Get("deployment_id"), 10, 64)
	}
	http.Redirect(w, r, components.WorkshopInstallsURL(0, id), http.StatusSeeOther)
}

// workshopReturnURL is where a non-htmx library or addon edit lands: the
// same-site return_url the form posted, else fallback.
func workshopReturnURL(r *http.Request, fallback string) string {
	u := r.FormValue("return_url")
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") && !strings.HasPrefix(u, "/\\") {
		return u
	}
	return fallback
}

// workshopAddonURL is an addon's page.
func workshopAddonURL(addonID int64) string {
	return fmt.Sprintf("/workshop/addon?addon_id=%d", addonID)
}

// respondWorkshopEdit answers a successful library or addon edit. htmx
// requests get the edited view back in place with a success toast: the
// addon page when the form came from it (view=addon), else the Libraries
// tab on sel. Plain posts redirect.
func (app *App) respondWorkshopEdit(w http.ResponseWriter, r *http.Request, sel workshopSelection, notice string) {
	addonView := r.FormValue("view") == "addon"
	if !isHTMXRequest(r) {
		fallback := pages.WorkshopLibraryURL(sel.GameID, sel.LibraryID)
		if addonView {
			addonID, _ := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
			fallback = workshopAddonURL(addonID)
		}
		http.Redirect(w, r, workshopReturnURL(r, fallback), http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	var view templ.Component
	if addonView {
		addonID, _ := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
		data, err := app.loadWorkshopAddonDetail(ctx, addonID)
		if err != nil {
			log.Printf("Error reloading addon %d after an edit: %v", addonID, err)
			writeHTMXError(w, r, httpStatusForError(err), notice+" Reload to see the change.")
			return
		}
		view = pages.WorkshopAddonDetailBody(data)
	} else {
		data := pages.WorkshopWorkspaceData{Tab: pages.WorkshopTabLibraries}
		var err error
		data.Libraries, data.FailedInstalls, err = app.loadWorkshopLibrariesTab(ctx, sel)
		if err != nil {
			log.Printf("Error reloading workshop libraries after an edit: %v", err)
			writeHTMXError(w, r, http.StatusBadGateway, notice+" Reload to see the change.")
			return
		}
		view = pages.WorkshopTabPanel(data)
	}
	setToast(w, toastSuccess, notice)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := view.Render(ctx, w); err != nil {
		log.Printf("Error rendering workshop view after an edit: %v", err)
	}
}

// failWorkshopEdit reports a failed library or addon edit as an error toast;
// the pane is left as it was.
func failWorkshopEdit(w http.ResponseWriter, r *http.Request, err error, action string) {
	log.Printf("Workshop edit failed (%s): %v", action, err)
	writeHTMXError(w, r, httpStatusForError(err), actionErrorMessage(err, action))
}

// workshopInstallDeploymentID is the deployment an install action targets.
// "config_id" is the field's older name; it always carried the deployment id.
func workshopInstallDeploymentID(r *http.Request) (int64, error) {
	v := r.FormValue("deployment_id")
	if v == "" {
		v = r.FormValue("config_id")
	}
	return strconv.ParseInt(v, 10, 64)
}

func (app *App) handleInstallAddon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, err := workshopInstallDeploymentID(r)
	if err != nil {
		app.respondWorkshopInstallAction(w, r, 0, "", "Pick a deployment to install on.")
		return
	}
	addonID, err := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
	if err != nil {
		app.respondWorkshopInstallAction(w, r, sgcID, "", "Pick an addon to install.")
		return
	}
	if _, err := app.grpc.InstallAddon(r.Context(), sgcID, addonID, false); err != nil {
		log.Printf("Error installing addon %d on deployment %d: %v", addonID, sgcID, err)
		app.respondWorkshopInstallAction(w, r, sgcID, "", "Install failed: "+grpcErrorMessage(err))
		return
	}
	app.respondWorkshopInstallAction(w, r, sgcID, "Install started.", "")
}

func (app *App) handleRemoveInstallation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sgcID, _ := workshopInstallDeploymentID(r)
	installationID, err := strconv.ParseInt(r.FormValue("installation_id"), 10, 64)
	if err != nil {
		app.respondWorkshopInstallAction(w, r, sgcID, "", "That installation could not be found. Reload and try again.")
		return
	}
	if err := app.grpc.RemoveInstallation(r.Context(), installationID); err != nil {
		log.Printf("Error removing installation %d: %v", installationID, err)
		app.respondWorkshopInstallAction(w, r, sgcID, "", "Remove failed: "+grpcErrorMessage(err))
		return
	}
	app.respondWorkshopInstallAction(w, r, sgcID, "Addon removed.", "")
}

func (app *App) handleResetInstallation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.FormValue("all_failed") != "" {
		app.retryAllFailedInstalls(w, r)
		return
	}
	sgcID, _ := workshopInstallDeploymentID(r)
	installationID, err := strconv.ParseInt(r.FormValue("installation_id"), 10, 64)
	if err != nil {
		app.respondWorkshopInstallAction(w, r, sgcID, "", "That installation could not be found. Reload and try again.")
		return
	}
	if _, err := app.grpc.ResetInstallation(r.Context(), installationID); err != nil {
		log.Printf("Error resetting installation %d: %v", installationID, err)
		app.respondWorkshopInstallAction(w, r, sgcID, "", "Retry failed: "+grpcErrorMessage(err))
		return
	}
	app.respondWorkshopInstallAction(w, r, sgcID, "Retry started.", "")
}

// retryAllFailedInstalls resets every failed install of the posted game's
// deployments. A partial failure names how many could not be retried and
// why, above the list.
func (app *App) retryAllFailedInstalls(w http.ResponseWriter, r *http.Request) {
	sel := workshopInstallsSelectionFrom(r)
	data, err := app.loadWorkshopInstallsTab(r.Context(), workshopInstallsSelection{GameID: sel.GameID})
	if err != nil {
		log.Printf("Error loading failed installs to retry: %v", err)
		writeHTMXError(w, r, http.StatusBadGateway, "Could not retry failed installs: the installs list could not be read.")
		return
	}
	var tried, failed int
	var firstErr error
	for _, dep := range data.Deployments {
		for _, inst := range dep.Installations {
			if inst.Status != "failed" {
				continue
			}
			tried++
			if _, err := app.grpc.ResetInstallation(r.Context(), inst.InstallationId); err != nil {
				log.Printf("Error resetting installation %d: %v", inst.InstallationId, err)
				failed++
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	switch {
	case tried == 0:
		app.respondWorkshopInstallAction(w, r, 0, "Nothing to retry: no installs have failed.", "")
	case failed > 0:
		app.respondWorkshopInstallAction(w, r, 0, "", fmt.Sprintf("Could not retry %d of %d failed installs: %s", failed, tried, grpcErrorMessage(firstErr)))
	default:
		app.respondWorkshopInstallAction(w, r, 0, fmt.Sprintf("Retrying %d failed installs.", tried), "")
	}
}

// respondWorkshopInstallAction swaps the Installs tab back in place after an
// install, retry or remove: an error shows on the deployment's card (or above
// the list for a game-wide action) and as a toast, a success as a toast.
// Without htmx it redirects to the Installs tab.
func (app *App) respondWorkshopInstallAction(w http.ResponseWriter, r *http.Request, sgcID int64, notice, actionErr string) {
	sel := workshopInstallsSelectionFrom(r)
	if r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, components.WorkshopInstallsURL(sel.GameID, 0), http.StatusSeeOther)
		return
	}
	data := pages.WorkshopWorkspaceData{Tab: pages.WorkshopTabInstalls}
	var err error
	data.Installs, err = app.loadWorkshopInstallsTab(r.Context(), workshopInstallsSelection{GameID: sel.GameID})
	if err != nil {
		log.Printf("Error reloading workshop installs after action on deployment %d: %v", sgcID, err)
		msg := notice
		if actionErr != "" {
			msg = actionErr
		}
		writeEditorToastError(w, r, http.StatusBadGateway, msg+" The installs list could not be reloaded.")
		return
	}
	data.FailedInstalls = data.Installs.FailedCount()
	if actionErr != "" {
		data.Installs.ActionDeploymentID = sgcID
		data.Installs.ActionError = actionErr
		setToast(w, "error", actionErr)
	} else if notice != "" {
		setToast(w, "success", notice)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.WorkshopTabPanel(data).Render(r.Context(), w); err != nil {
		log.Printf("Error rendering workshop installs panel: %v", err)
	}
}

func (app *App) handleFetchAddonMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	gameIDStr := r.FormValue("game_id")
	workshopID := r.FormValue("workshop_id")
	platformType := r.FormValue("platform_type")

	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}

	addon, err := app.grpc.FetchAddonMetadata(ctx, gameID, workshopID, platformType)
	if err != nil {
		log.Printf("Error fetching metadata: %v", err)
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`<div style="padding:10px;background:#fef2f2;color:#991b1b;border-radius:4px;margin-top:10px;border:1px solid #fecaca;">Failed to fetch from Steam. Check the Workshop ID and Game.</div>`))
		return
	}

	presets, _ := app.grpc.ListAddonPathPresets(ctx, gameID)

	// Return a confirmation/edit form inline via HTMX
	w.Header().Set("Content-Type", "text/html")
	sizeStr := ""
	if addon.FileSizeBytes > 0 {
		sizeStr = strconv.FormatFloat(float64(addon.FileSizeBytes)/1048576, 'f', 2, 64) + " MB"
	}
	typeLabel := "Addon"
	isCollectionStr := "false"
	if addon.IsCollection {
		typeLabel = "Collection"
		isCollectionStr = "true"
		// A collection reports 0 bytes from Steam — its content lives on its children,
		// which are created as their own addons (with their own real sizes) on save.
		sizeStr = strconv.FormatInt(int64(addon.CollectionItemCount), 10) + " items on save"
	}
	fileSizeBytesStr := strconv.FormatInt(addon.FileSizeBytes, 10)

	presetOptions := ""
	if len(presets) != 1 {
		presetOptions = `<option value="0">— none —</option>`
	}
	for _, p := range presets {
		selected := ""
		if len(presets) == 1 {
			selected = ` selected`
		}
		presetOptions += `<option value="` + strconv.FormatInt(p.PresetId, 10) + `"` + selected + `>` + p.Name + ` (` + p.InstallationPath + `)</option>`
	}

	w.Write([]byte(`<div style="margin-top:14px;border:2px solid #10b981;border-radius:8px;background:#f0fdf4;padding:16px;">
<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px;">
<strong style="color:#065f46;">Fetched successfully — review and save</strong>
<span style="font-size:12px;color:#6b7280;">` + typeLabel + ` · ` + workshopID + `</span>
</div>
<form method="POST" action="/workshop/create-addon" style="display:grid;grid-template-columns:1fr 1fr;gap:10px;">
<input type="hidden" name="game_id" value="` + gameIDStr + `">
<input type="hidden" name="workshop_id" value="` + workshopID + `">
<input type="hidden" name="platform_type" value="` + platformType + `">
<input type="hidden" name="file_size_bytes" value="` + fileSizeBytesStr + `">
<input type="hidden" name="is_collection" value="` + isCollectionStr + `">
<div>
<label style="font-size:12px;font-weight:600;color:#374151;display:block;margin-bottom:3px;">Name</label>
<input type="text" name="name" value="` + addon.Name + `" required style="width:100%;padding:7px 10px;border:1px solid #d1d5db;border-radius:5px;font-size:14px;">
</div>
<div>
<label style="font-size:12px;font-weight:600;color:#374151;display:block;margin-bottom:3px;">Size / Type</label>
<input type="text" value="` + sizeStr + ` · ` + typeLabel + `" disabled style="width:100%;padding:7px 10px;border:1px solid #e5e7eb;border-radius:5px;font-size:14px;background:#f9fafb;color:#9ca3af;">
</div>
<div style="grid-column:span 2;">
<label style="font-size:12px;font-weight:600;color:#374151;display:block;margin-bottom:3px;">Description</label>
<textarea name="description" rows="2" style="width:100%;padding:7px 10px;border:1px solid #d1d5db;border-radius:5px;font-size:13px;font-family:inherit;resize:vertical;">` + addon.Description + `</textarea>
</div>
<div>
<label style="font-size:12px;font-weight:600;color:#374151;display:block;margin-bottom:3px;">Path Preset</label>
<select name="preset_id" style="width:100%;padding:7px 10px;border:1px solid #d1d5db;border-radius:5px;font-size:14px;">` + presetOptions + `</select>
</div>
<div>
<label style="font-size:12px;font-weight:600;color:#374151;display:block;margin-bottom:3px;">Installation Path <span style="font-weight:400;color:#6b7280;">(overrides preset)</span></label>
<input type="text" name="installation_path" placeholder="e.g. /serverfiles/game/addons" style="width:100%;padding:7px 10px;border:1px solid #d1d5db;border-radius:5px;font-size:14px;">
</div>
<div style="grid-column:span 2;display:flex;justify-content:flex-end;gap:8px;margin-top:4px;">
<button type="submit" class="btn btn-primary">Save Addon</button>
</div>
</form>
</div>`))
}

func (app *App) handleCreateAddon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	gameIDStr := r.FormValue("game_id")
	workshopID := r.FormValue("workshop_id")
	platformType := r.FormValue("platform_type")
	name := r.FormValue("name")
	description := r.FormValue("description")
	fileSizeBytesStr := r.FormValue("file_size_bytes")
	isCollectionStr := r.FormValue("is_collection")
	installationPath := r.FormValue("installation_path")
	presetIDStr := r.FormValue("preset_id")

	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}

	var fileSizeBytes int64
	if fileSizeBytesStr != "" {
		fileSizeBytes, _ = strconv.ParseInt(fileSizeBytesStr, 10, 64)
	}
	isCollection := isCollectionStr == "true"
	var presetID int64
	if presetIDStr != "" {
		presetID, _ = strconv.ParseInt(presetIDStr, 10, 64)
	}

	_, err = app.grpc.CreateAddon(ctx, gameID, workshopID, platformType, name, description, fileSizeBytes, isCollection, installationPath, presetID)
	if err != nil {
		log.Printf("Error creating addon: %v", err)
		http.Error(w, "Failed to create addon", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, workshopReturnURL(r, pages.WorkshopLibraryURL(gameID, 0)), http.StatusSeeOther)
}

func (app *App) handleUpdateAddonDetails(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	addonID, err := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid addon_id", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Give the addon a name.")
		return
	}
	addon, err := app.grpc.UpdateAddon(r.Context(), addonID, name, r.FormValue("description"))
	if err != nil {
		failWorkshopEdit(w, r, err, "save this addon")
		return
	}
	app.respondWorkshopEdit(w, r, workshopSelection{GameID: addon.GetGameId()}, "Saved "+name+".")
}

func (app *App) handleUpdateLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sel := workshopSelectionFrom(r)
	if sel.LibraryID == 0 {
		http.Error(w, "Invalid library_id", http.StatusBadRequest)
		return
	}
	var presetID int64
	if v := r.FormValue("preset_id"); v != "" {
		var err error
		if presetID, err = strconv.ParseInt(v, 10, 64); err != nil {
			http.Error(w, "Invalid preset_id", http.StatusBadRequest)
			return
		}
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Give the library a name.")
		return
	}
	if _, err := app.grpc.UpdateLibrary(r.Context(), sel.LibraryID, name, r.FormValue("description"), presetID); err != nil {
		failWorkshopEdit(w, r, err, "save this library")
		return
	}
	app.respondWorkshopEdit(w, r, sel, "Saved "+name+".")
}

// AvailableAddonsData holds data for the HTMX available addons partial
// LEGACY: These types are no longer used (migrated to templ components)
// type AvailableAddonsData struct {
// 	Addons    []*manmanpb.WorkshopAddon
// 	LibraryID int64
// }
// type AvailableLibrariesData struct {
// 	Libraries []*manmanpb.WorkshopLibrary
// 	LibraryID int64
// }

func (app *App) handleAvailableAddons(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	libraryIDStr := r.URL.Query().Get("library_id")
	q := strings.ToLower(r.URL.Query().Get("q"))

	libraryID, err := strconv.ParseInt(libraryIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid library_id", http.StatusBadRequest)
		return
	}

	library, err := app.grpc.GetLibrary(ctx, libraryID)
	if err != nil {
		http.Error(w, "Failed to fetch library", http.StatusInternalServerError)
		return
	}

	allAddons, _ := app.grpc.ListWorkshopAddons(ctx, 0, 200, library.GameId)
	libraryAddons, _ := app.grpc.GetLibraryAddons(ctx, libraryID)

	inLibrary := make(map[int64]bool)
	for _, a := range libraryAddons {
		inLibrary[a.AddonId] = true
	}

	var available []*manmanpb.WorkshopAddon
	for _, a := range allAddons {
		if inLibrary[a.AddonId] {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(a.Name), q) && !strings.Contains(a.WorkshopId, q) {
			continue
		}
		available = append(available, a)
	}

	w.Header().Set("Content-Type", "text/html")
	RenderTempl(w, r, "", components.WorkshopAvailableAddons(components.WorkshopAvailableAddonsProps{
		Addons:    available,
		LibraryID: libraryID,
	}))
}

func (app *App) handleAvailableLibraries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	libraryIDStr := r.URL.Query().Get("library_id")
	q := strings.ToLower(r.URL.Query().Get("q"))

	libraryID, err := strconv.ParseInt(libraryIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid library_id", http.StatusBadRequest)
		return
	}

	library, err := app.grpc.GetLibrary(ctx, libraryID)
	if err != nil {
		http.Error(w, "Failed to fetch library", http.StatusInternalServerError)
		return
	}

	allLibraries, _ := app.grpc.ListLibraries(ctx, 200, 0, library.GameId)
	childLibraries, _ := app.grpc.GetChildLibraries(ctx, libraryID)

	isChild := make(map[int64]bool)
	for _, cl := range childLibraries {
		isChild[cl.LibraryId] = true
	}

	var available []*manmanpb.WorkshopLibrary
	for _, lib := range allLibraries {
		if lib.LibraryId == libraryID || isChild[lib.LibraryId] {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(lib.Name), q) {
			continue
		}
		available = append(available, lib)
	}

	w.Header().Set("Content-Type", "text/html")
	RenderTempl(w, r, "", components.WorkshopAvailableLibraries(components.WorkshopAvailableLibrariesProps{
		Libraries: available,
		LibraryID: libraryID,
	}))
}

func (app *App) handleDeleteAddon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	addonID, err := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid addon_id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	// The game is looked up first so the redirect lands on its libraries.
	target := "/workshop"
	if addon, err := app.grpc.GetWorkshopAddon(ctx, addonID); err == nil {
		target = pages.WorkshopLibraryURL(addon.GameId, 0)
	}
	if err := app.grpc.DeleteAddon(ctx, addonID); err != nil {
		failWorkshopEdit(w, r, err, "delete this addon")
		return
	}
	if isHTMXRequest(r) {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// handleLibraryDetail retires the standalone library page: the library
// opens on the Workshop Libraries tab.
func (app *App) handleLibraryDetail(w http.ResponseWriter, r *http.Request) {
	libraryID, err := strconv.ParseInt(r.URL.Query().Get("library_id"), 10, 64)
	if err != nil {
		http.Error(w, "library_id required", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, pages.WorkshopLibraryURL(0, libraryID), http.StatusMovedPermanently)
}

// handleBulkAddCollection adds a Steam collection's current items to a
// library in one action. htmx requests get the library back with the
// import's outcome; plain posts land on the per-item results page.
func (app *App) handleBulkAddCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gameID, err := strconv.ParseInt(r.FormValue("game_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}
	libraryID, err := strconv.ParseInt(r.FormValue("library_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid library_id", http.StatusBadRequest)
		return
	}
	collectionInput := r.FormValue("collection_input")
	// An empty input can never resolve to a collection, so no RPC is made.
	if strings.TrimSpace(collectionInput) == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Enter a collection ID or Workshop URL.")
		return
	}
	presetID, _ := strconv.ParseInt(r.FormValue("preset_id"), 10, 64)

	resp, err := app.grpc.AddCollectionToLibrary(r.Context(), gameID, libraryID, collectionInput, presetID)
	if err != nil {
		failWorkshopEdit(w, r, err, "add this collection")
		return
	}
	if !isHTMXRequest(r) {
		http.Redirect(w, r, pages.WorkshopBatchStatusURL(resp.BatchJobId), http.StatusSeeOther)
		return
	}
	result := workshopBatchResult(resp.BatchJobId, resp.TotalItems, resp.SucceededItems, resp.FailedItems, resp.Results)
	sel := workshopSelection{GameID: gameID, LibraryID: libraryID, AddTab: pages.WorkshopAddCollection, LastBatch: &result}
	app.respondWorkshopEdit(w, r, sel, fmt.Sprintf("Added %d of %d from the collection.", resp.SucceededItems, resp.TotalItems))
}

// workshopBatchResult keeps an import's totals and failed items.
func workshopBatchResult(jobID int64, total, succeeded, failed int32, items []*manmanpb.BatchItemResult) pages.WorkshopBatchResult {
	out := pages.WorkshopBatchResult{BatchJobID: jobID, Total: total, Succeeded: succeeded, Failed: failed}
	for _, it := range items {
		if it.Status != "succeeded" {
			out.Failures = append(out.Failures, it)
		}
	}
	return out
}

// handleBatchCreateAddons creates an addon per pasted Workshop ID or URL and
// adds them to the library. Per-line failures are reported per item, not as
// a request error.
func (app *App) handleBatchCreateAddons(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gameID, err := strconv.ParseInt(r.FormValue("game_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}
	libraryID, err := strconv.ParseInt(r.FormValue("library_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid library_id", http.StatusBadRequest)
		return
	}
	entries := r.FormValue("entries")
	// Only a wholly empty block is rejected here; bad lines are reported per item.
	if strings.TrimSpace(entries) == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Paste at least one Workshop ID or URL.")
		return
	}
	presetID, _ := strconv.ParseInt(r.FormValue("preset_id"), 10, 64)

	resp, err := app.grpc.BatchCreateAddons(r.Context(), gameID, libraryID, entries, presetID)
	if err != nil {
		failWorkshopEdit(w, r, err, "add these addons")
		return
	}
	if !isHTMXRequest(r) {
		http.Redirect(w, r, pages.WorkshopBatchStatusURL(resp.BatchJobId), http.StatusSeeOther)
		return
	}
	result := workshopBatchResult(resp.BatchJobId, resp.TotalItems, resp.SucceededItems, resp.FailedItems, resp.Results)
	sel := workshopSelection{GameID: gameID, LibraryID: libraryID, AddTab: pages.WorkshopAddIDs, LastBatch: &result}
	app.respondWorkshopEdit(w, r, sel, fmt.Sprintf("Added %d of %d addons.", resp.SucceededItems, resp.TotalItems))
}

func (app *App) handleCreateLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gameID, err := strconv.ParseInt(r.FormValue("game_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}
	var presetID int64
	if v := r.FormValue("preset_id"); v != "" {
		if presetID, err = strconv.ParseInt(v, 10, 64); err != nil {
			http.Error(w, "Invalid preset_id", http.StatusBadRequest)
			return
		}
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		writeHTMXError(w, r, http.StatusBadRequest, "Give the library a name.")
		return
	}
	lib, err := app.grpc.CreateLibrary(r.Context(), gameID, name, r.FormValue("description"), presetID)
	if err != nil {
		failWorkshopEdit(w, r, err, "create this library")
		return
	}
	app.respondWorkshopEdit(w, r, workshopSelection{GameID: gameID, LibraryID: lib.GetLibraryId()}, "Created "+name+".")
}

func (app *App) handleDeleteLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sel := workshopSelectionFrom(r)
	if sel.LibraryID == 0 {
		http.Error(w, "Invalid library_id", http.StatusBadRequest)
		return
	}
	if err := app.grpc.DeleteLibrary(r.Context(), sel.LibraryID); err != nil {
		failWorkshopEdit(w, r, err, "delete this library")
		return
	}
	sel.LibraryID = 0
	app.respondWorkshopEdit(w, r, sel, "Library deleted.")
}

func (app *App) handleAddAddonToLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sel := workshopSelectionFrom(r)
	addonID, err := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
	if err != nil || sel.LibraryID == 0 {
		http.Error(w, "Invalid library_id or addon_id", http.StatusBadRequest)
		return
	}
	if err := app.grpc.AddAddonToLibrary(r.Context(), sel.LibraryID, addonID); err != nil {
		failWorkshopEdit(w, r, err, "add this addon")
		return
	}
	app.respondWorkshopEdit(w, r, sel, "Addon added to the library.")
}

func (app *App) handleRemoveAddonFromLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sel := workshopSelectionFrom(r)
	addonID, err := strconv.ParseInt(r.FormValue("addon_id"), 10, 64)
	if err != nil || sel.LibraryID == 0 {
		http.Error(w, "Invalid library_id or addon_id", http.StatusBadRequest)
		return
	}
	if err := app.grpc.RemoveAddonFromLibrary(r.Context(), sel.LibraryID, addonID); err != nil {
		failWorkshopEdit(w, r, err, "remove this addon")
		return
	}
	app.respondWorkshopEdit(w, r, sel, "Addon removed from the library.")
}

func (app *App) handleAddLibraryReference(w http.ResponseWriter, r *http.Request) {
	app.changeLibraryReference(w, r, true)
}

func (app *App) handleRemoveLibraryReference(w http.ResponseWriter, r *http.Request) {
	app.changeLibraryReference(w, r, false)
}

// changeLibraryReference nests (add) or un-nests a library in another and
// reopens the parent.
func (app *App) changeLibraryReference(w http.ResponseWriter, r *http.Request, add bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	parentID, err := strconv.ParseInt(r.FormValue("parent_library_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid parent_library_id", http.StatusBadRequest)
		return
	}
	childID, err := strconv.ParseInt(r.FormValue("child_library_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid child_library_id", http.StatusBadRequest)
		return
	}
	sel := workshopSelectionFrom(r)
	sel.LibraryID = parentID
	if add {
		if err := app.grpc.AddLibraryReference(r.Context(), parentID, childID); err != nil {
			failWorkshopEdit(w, r, err, "include this library")
			return
		}
		app.respondWorkshopEdit(w, r, sel, "Library included.")
		return
	}
	if err := app.grpc.RemoveLibraryReference(r.Context(), parentID, childID); err != nil {
		failWorkshopEdit(w, r, err, "stop including this library")
		return
	}
	app.respondWorkshopEdit(w, r, sel, "Library no longer included.")
}

func (app *App) handlePresetsForGame(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	gameIDStr := r.URL.Query().Get("game_id")

	gameID, err := strconv.ParseInt(gameIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid game_id", http.StatusBadRequest)
		return
	}

	presets, err := app.grpc.ListAddonPathPresets(ctx, gameID)
	if err != nil {
		log.Printf("Error fetching presets: %v", err)
		presets = []*manmanpb.GameAddonPathPreset{}
	}

	// Return HTML for preset selector
	w.Header().Set("Content-Type", "text/html")
	fmt.Fprintf(w, `<label>Default Path Preset <small style="color:#9ca3af;">(Optional)</small></label>
<select name="preset_id">
    <option value="">-- No preset --</option>`)

	for _, preset := range presets {
		fmt.Fprintf(w, `<option value="%d">%s (%s)</option>`,
			preset.PresetId, preset.Name, preset.InstallationPath)
	}

	fmt.Fprintf(w, `</select>`)
}

// handleWorkshopBatchStatus renders an import's per-item results in the
// workspace shell. Reloads are manual.
func (app *App) handleWorkshopBatchStatus(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	ctx := r.Context()
	batchJobID, err := strconv.ParseInt(r.URL.Query().Get("batch_job_id"), 10, 64)
	if err != nil {
		http.Error(w, "batch_job_id required", http.StatusBadRequest)
		return
	}
	layoutData, err := app.buildTemplLayoutData(r, "Workshop import", "Workshop", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}
	data := pages.WorkshopBatchStatusPageData{
		Workspace:  components.WorkspaceData{Layout: layoutData, Active: components.SectionWorkshop},
		BatchJobID: batchJobID,
	}
	job, items, err := app.grpc.GetBatchJob(ctx, batchJobID)
	if err != nil {
		// An unknown job renders the not-found state rather than an error page.
		log.Printf("Error fetching batch job %d: %v", batchJobID, err)
	} else {
		data.Job, data.Items = job, items
		if lib, err := app.grpc.GetLibrary(ctx, job.LibraryId); err != nil {
			log.Printf("Error fetching library %d of batch job %d: %v", job.LibraryId, batchJobID, err)
		} else {
			data.LibraryName = lib.Name
		}
	}
	if err := RenderTempl(w, r, "Workshop import", pages.WorkshopBatchStatus(data)); err != nil {
		log.Printf("Error rendering batch status: %v", err)
	}
}

// handleWorkshopCache renders the Admin fleet-wide Workshop cache visibility
// view for a single addon (FR10, plan #2175): every content-addressed cache
// entry, which hosts hold a copy, and each entry's staleness -- from one
// place, without querying hosts one at a time. Manual reload only, same M4
// boundary as the batch-status view: no polling or SSE.
func (app *App) handleWorkshopCache(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	ctx := r.Context()

	addonIDStr := r.URL.Query().Get("addon_id")
	if addonIDStr == "" {
		http.Error(w, "addon_id required", http.StatusBadRequest)
		return
	}

	addonID, err := strconv.ParseInt(addonIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid addon_id", http.StatusBadRequest)
		return
	}

	addonName, entries := app.loadWorkshopCacheViewData(ctx, addonID)

	breadcrumbs := []components.Breadcrumb{
		{Label: "Workshop", URL: "/workshop"},
		{Label: addonName, URL: fmt.Sprintf("/workshop/addon?addon_id=%d", addonID)},
		{Label: "Cache", URL: ""},
	}
	layoutData, err := app.buildTemplLayoutData(r, "Workshop Cache", "workshop", user, breadcrumbs)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}

	data := pages.WorkshopCachePageData{
		Layout:      layoutData,
		AddonID:     addonID,
		Entries:     entries,
		VerifyState: r.URL.Query().Get("verify_status"),
		VerifyServerID: func() int64 {
			id, _ := strconv.ParseInt(r.URL.Query().Get("verify_server_id"), 10, 64)
			return id
		}(),
	}

	RenderTempl(w, r, "Workshop Cache", pages.WorkshopCache(data))
}

// loadWorkshopCacheViewData gathers the two RPC-backed pieces both the
// full-page cache view (handleWorkshopCache) and the Cache Blade
// (handleWorkshopCacheBlade, handleWorkshopCacheVerify/Evict's HX-Request
// branch -- task #2362, FR7 C35) need: a best-effort addon display name and
// its cache entries. Addon name resolution failure never fails the caller
// (see handleWorkshopCache's original doc comment) -- ListAddonCacheEntries
// is the RPC that actually determines whether the addon exists.
func (app *App) loadWorkshopCacheViewData(ctx context.Context, addonID int64) (addonName string, entries []*manmanpb.WorkshopCacheEntry) {
	addonName = fmt.Sprintf("Addon %d", addonID)
	if addon, addonErr := app.grpc.GetWorkshopAddon(ctx, addonID); addonErr == nil && addon.Name != "" {
		addonName = addon.Name
	}

	var err error
	entries, err = app.grpc.ListAddonCacheEntries(ctx, addonID)
	if err != nil {
		// Unknown addon_id (control-api returns NotFound) renders the empty
		// state rather than an error page, matching the batch-status view's
		// precedent for a read-only lookup by id.
		log.Printf("Error fetching workshop cache entries for addon %d: %v", addonID, err)
		entries = nil
	}
	return addonName, entries
}

// handleWorkshopCacheBlade renders the Cache Blade fragment (task #2362,
// FR7 C35) opened via hx-get from the Workshop top-level page's Cache
// section -- the same data as handleWorkshopCache, but as a bare
// components.Blade fragment (pages.WorkshopCacheBlade.Render) rather than a
// full-page navigation to "/workshop/cache", matching
// handleGameConfigEditorGet's fragment-rendering shape.
func (app *App) handleWorkshopCacheBlade(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	addonIDStr := r.URL.Query().Get("addon_id")
	addonID, err := strconv.ParseInt(addonIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid addon_id", http.StatusBadRequest)
		return
	}

	addonName, entries := app.loadWorkshopCacheViewData(ctx, addonID)

	data := pages.WorkshopCacheBladeData{
		AddonID:   addonID,
		AddonName: addonName,
		Entries:   entries,
	}

	w.Header().Set("Content-Type", "text/html")
	if err := pages.WorkshopCacheBlade(data).Render(ctx, w); err != nil {
		log.Printf("Error rendering Cache Blade for addon %d: %v", addonID, err)
	}
}

// handleWorkshopCacheVerify dispatches an Admin's on-demand SteamCMD verify of a single
// cache entry (FR11, plan #2175, #2186). Dispatch is fire-and-forget from this handler's
// perspective -- the up-to-date/changed outcome is not part of the RPC response and only
// appears on the cache view's next manual reload (same M4 boundary as the rest of this
// view: no polling/SSE).
//
// Two response shapes, chosen by the "HX-Request" header (task #2362, FR7
// C35): the plain-POST full-page form on "/workshop/cache" (workshop_cache.templ,
// no HX-Request header) keeps its pre-existing redirect-with-query-param
// behavior unchanged (NFR6); the Cache Blade's hx-post form
// (WorkshopCacheBladeBody, "/workshop") instead renders the updated blade
// body fragment directly, so the outcome banner and the reloaded entries
// list land in place without navigating off "/workshop".
func (app *App) handleWorkshopCacheVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	addonIDStr := r.FormValue("addon_id")
	cacheEntryIDStr := r.FormValue("cache_entry_id")

	addonID, err := strconv.ParseInt(addonIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid addon_id", http.StatusBadRequest)
		return
	}
	cacheEntryID, err := strconv.ParseInt(cacheEntryIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid cache_entry_id", http.StatusBadRequest)
		return
	}

	isHTMX := r.Header.Get("HX-Request") == "true"
	redirectURL := fmt.Sprintf("/workshop/cache?addon_id=%d", addonID)

	// serverID 0: let control-api pick a host that already holds a copy (FR11).
	resp, err := app.grpc.VerifyCacheEntry(ctx, cacheEntryID, 0)
	if err != nil {
		log.Printf("Error dispatching workshop cache verify for cache_entry_id %d: %v", cacheEntryID, err)
		if isHTMX {
			app.renderWorkshopCacheBladeBody(w, r, addonID, "error", 0, "")
			return
		}
		http.Redirect(w, r, redirectURL+"&verify_status=error", http.StatusSeeOther)
		return
	}

	if !resp.Dispatched {
		// no_host_available is a real, reportable outcome, not an error (issue: "renders
		// as a clear inline message, not an error toast").
		if isHTMX {
			app.renderWorkshopCacheBladeBody(w, r, addonID, resp.Status, 0, "")
			return
		}
		http.Redirect(w, r, redirectURL+"&verify_status="+resp.Status, http.StatusSeeOther)
		return
	}

	if isHTMX {
		app.renderWorkshopCacheBladeBody(w, r, addonID, "dispatched", resp.ServerId, "")
		return
	}
	http.Redirect(w, r, fmt.Sprintf("%s&verify_status=dispatched&verify_server_id=%d", redirectURL, resp.ServerId), http.StatusSeeOther)
}

// renderWorkshopCacheBladeBody re-loads the Cache Blade's data and renders
// WorkshopCacheBladeBody directly (task #2362, FR7 C35) -- the HX-Request
// response shape for handleWorkshopCacheVerify/handleWorkshopCacheEvict,
// swapped into the Blade in place of workshopCacheBladeBodyID (see that
// const's doc comment).
func (app *App) renderWorkshopCacheBladeBody(w http.ResponseWriter, r *http.Request, addonID int64, verifyState string, verifyServerID int64, evictError string) {
	ctx := r.Context()
	_, entries := app.loadWorkshopCacheViewData(ctx, addonID)

	data := pages.WorkshopCacheBladeData{
		AddonID:        addonID,
		Entries:        entries,
		VerifyState:    verifyState,
		VerifyServerID: verifyServerID,
		EvictError:     evictError,
	}

	w.Header().Set("Content-Type", "text/html")
	if err := pages.WorkshopCacheBladeBody(data).Render(ctx, w); err != nil {
		log.Printf("Error rendering Cache Blade body for addon %d: %v", addonID, err)
	}
}

// handleWorkshopCacheEvict implements FR12's UI entry point: Admin manual
// eviction of exactly one content-addressed cache entry, submitted from the
// confirmation step on workshop_cache.templ (or the Cache Blade's
// hx-post equivalent, task #2362 FR7 C35) that names the specific content
// version being evicted (the destructive scope is exactly one version, and
// the confirmation makes that unambiguous before the request is sent).
//
// Same "HX-Request" response-shape split as handleWorkshopCacheVerify: the
// plain-POST full-page form keeps its redirect-back-to-"/workshop/cache"
// behavior (NFR6); the Cache Blade's hx-post form gets the updated blade
// body rendered directly, so the evicted row disappears without navigating
// off "/workshop".
func (app *App) handleWorkshopCacheEvict(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()

	addonIDStr := r.FormValue("addon_id")
	addonID, err := strconv.ParseInt(addonIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid addon_id", http.StatusBadRequest)
		return
	}

	isHTMX := r.Header.Get("HX-Request") == "true"

	cacheEntryID, err := strconv.ParseInt(r.FormValue("cache_entry_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid cache_entry_id", http.StatusBadRequest)
		return
	}

	if _, err := app.grpc.EvictCacheEntry(ctx, cacheEntryID); err != nil {
		log.Printf("Error evicting workshop cache entry %d: %v", cacheEntryID, err)
		if isHTMX {
			app.renderWorkshopCacheBladeBody(w, r, addonID, "", 0, "Could not evict this cache entry. Please try again.")
			return
		}
		http.Error(w, "Failed to evict cache entry", http.StatusInternalServerError)
		return
	}

	if isHTMX {
		app.renderWorkshopCacheBladeBody(w, r, addonID, "", 0, "")
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/workshop/cache?addon_id=%d", addonID), http.StatusSeeOther)
}
