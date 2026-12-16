package main

import (
	"log"
	"net/http"

	"github.com/whale-net/everything/libs/go/htmxauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/pages"
)

// handleFirmware lists recorded prod firmware for the chosen app. Read-only:
// promotion goes through the generic promote flow, not this list.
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
		owners = append(owners, a.GetDomain()+"/"+a.GetName())
	}

	var rows []*pb.FirmwareArtifact
	var next, errMsg string
	if owner != "" {
		resp, err := app.registry.Artifact.ListFirmwareArtifacts(r.Context(), &pb.ListFirmwareArtifactsRequest{
			Owner: owner, PageToken: r.URL.Query().Get("page_token"),
		})
		if err != nil {
			log.Printf("ListFirmwareArtifacts failed: %v", err)
			errMsg = "Failed to load firmware: " + err.Error()
		} else {
			rows, next = resp.GetFirmware(), resp.GetNextPageToken()
		}
	}

	if err := RenderTempl(w, r, "Firmware", pages.Firmware(user, owners, owner, rows, next, errMsg)); err != nil {
		log.Printf("Failed to render firmware page: %v", err)
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
	}
}
