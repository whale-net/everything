package main

import (
	"log"
	"net/http"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

func (app *App) handleConfigStrategiesDocs(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	breadcrumbs := []components.Breadcrumb{
		{Label: "Configuration Strategies", URL: "/config-strategies"},
	}

	layoutData, err := app.buildTemplLayoutData(r, "Configuration Strategies", "docs", user, breadcrumbs)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if err := RenderTempl(w, r, "Configuration Strategies", pages.ConfigStrategiesDocs(layoutData)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
