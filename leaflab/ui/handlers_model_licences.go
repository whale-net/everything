package main

import (
	"net/http"

	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxui"
)

const modelLicencesTitle = "Third-party licences · LeafLab"

// handleModelLicences renders GET /models/licences.
func (app *App) handleModelLicences(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	components := modelassets.Components()
	licences := make([]pages.ModelLicence, 0, len(components))
	for _, component := range components {
		links := make([]pages.ModelLicenceLink, 0, len(component.SourceLinks))
		for _, link := range component.SourceLinks {
			links = append(links, pages.ModelLicenceLink{Label: link.Label, URL: link.URL})
		}
		licences = append(licences, pages.ModelLicence{
			ID:               component.ID,
			Name:             component.Name,
			Version:          component.Version,
			Copyright:        component.Copyright,
			LicenceName:      component.LicenceName,
			LicenceText:      component.LicenceText,
			VersionBestKnown: component.VersionBestKnown,
			SHA256:           component.SHA256,
			SHA256Subject:    component.SHA256Subject,
			ServedWASMSHA256: component.ServedWASMSHA256,
			SourceLinks:      links,
		})
	}
	data := pages.ModelLicencesPageData{
		Title:    modelLicencesTitle,
		Themes:   htmxui.Themes,
		Licences: licences,
	}
	if user := htmxauth.GetUser(r.Context()); user != nil {
		data.Username = user.PreferredUsername
		if data.Username == "" {
			data.Username = user.Name
		}
	}
	if err := pages.ModelLicencesPage(data).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render model licences page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
