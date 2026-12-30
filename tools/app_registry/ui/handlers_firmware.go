package main

import (
	"log"
	"net/http"

	"github.com/whale-net/everything/libs/go/htmxauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/matrix"
	"github.com/whale-net/everything/tools/app_registry/ui/pages"
	"github.com/whale-net/everything/tools/app_registry/ui/viewdata"
)

// handleFirmware lists every recorded build for the chosen firmware app; the
// app picker offers only apps with app_type "firmware". Read-only:
// promotion lives on /deployments, so no promote action is offered here.
func (app *App) handleFirmware(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())
	owner := r.URL.Query().Get("owner")

	appsResp, err := app.registry.App.ListApps(r.Context(), &pb.ListAppsRequest{})
	if err != nil {
		log.Printf("ListApps failed: %v", err)
		http.Error(w, "Failed to load apps from app-registry-api: "+err.Error(), http.StatusBadGateway)
		return
	}
	owners := make([]string, 0, len(appsResp.GetApps()))
	for _, a := range appsResp.GetApps() {
		if !matrix.IsFirmwareApp(a) {
			continue
		}
		owners = append(owners, a.GetDomain()+"/"+a.GetName())
	}

	var rows []*viewdata.FirmwareBuildRow
	var errMsg string
	if owner != "" {
		// Links from /deployments carry the owner full name; normalise so the
		// picker selection matches the domain/app list.
		if norm, nerr := firmwareOwner(r.Context(), app.registry, owner); nerr == nil {
			owner = norm
		}
		rows, err = app.buildFirmwareRows(r.Context(), owner)
		if err != nil {
			log.Printf("buildFirmwareRows(%q) failed: %v", owner, err)
			errMsg = "Failed to load firmware: " + err.Error()
		}
	}

	if err := RenderTempl(w, r, "Firmware", pages.Firmware(user, owners, owner, rows, errMsg)); err != nil {
		log.Printf("Failed to render firmware page: %v", err)
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
	}
}

// handleFirmwareDownload redirects to the presigned URL for one firmware
// build so the browser starts the download.
func (app *App) handleFirmwareDownload(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("artifact_id")
	if id == "" {
		http.Error(w, "artifact_id is required", http.StatusBadRequest)
		return
	}
	resp, err := app.registry.Artifact.DownloadFirmware(r.Context(), &pb.DownloadFirmwareRequest{ArtifactId: id})
	if err != nil {
		log.Printf("DownloadFirmware(%q) failed: %v", id, err)
		http.Error(w, "Failed to prepare download: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, resp.GetUrl(), http.StatusFound)
}
