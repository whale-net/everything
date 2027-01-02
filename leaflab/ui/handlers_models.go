package main

import (
	"net/http"

	"github.com/whale-net/everything/leaflab/models"
	"github.com/whale-net/everything/leaflab/ui/modelassets"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxui"
)

const modelsPageTitle = "3D models · LeafLab"

// handleModels serves GET /models, every catalogue model grouped by enclosure.
func (app *App) handleModels(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	data := pages.ModelsPageData{
		Title:            modelsPageTitle,
		Username:         modelPageUsername(r),
		Themes:           htmxui.Themes,
		Enclosures:       modelPageEnclosures(),
		GalleryScriptURL: modelassets.URL("model_gallery.js"),
	}
	if err := pages.ModelsPage(data).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render models page", "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// handleModelDetail serves GET /models/{id}, one model with its STL download.
func (app *App) handleModelDetail(w http.ResponseWriter, r *http.Request) {
	setModelPageHeaders(w)
	w.Header().Set("Content-Security-Policy", modelDetailCSP)
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	model, ok := models.ByID(id)
	if !ok {
		app.renderModelNotFound(w, r)
		return
	}
	enclosure, siblings := modelPageEnclosureAndSiblings(id)
	data := pages.ModelDetailPageData{
		Title:              model.Name + " · " + modelsPageTitle,
		Username:           modelPageUsername(r),
		Themes:             htmxui.Themes,
		Model:              modelPagePartFromModel(model),
		EnclosureName:      enclosure.Name,
		EnclosureHolds:     enclosure.Holds,
		Siblings:           siblings,
		ViewerScriptURL:    modelassets.URL("model_viewer.js"),
		CustomizeScriptURL: modelassets.URL("model_customize.js"),
		AssetBase:          "/models/assets/" + modelassets.Version() + "/",
		Parameters:         modelPageParameters(model.Parameters),
		NoParametersNote:   model.NoParametersNote,
		FixedNote:          model.FixedNote,
	}
	if err := pages.ModelDetailPage(data).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render model detail page", "model_id", id, "err", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (app *App) renderModelNotFound(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNotFound)
	data := pages.ModelsPageData{
		Title:    "Model not found · " + modelsPageTitle,
		Username: modelPageUsername(r),
		Themes:   htmxui.Themes,
	}
	if err := pages.ModelNotFoundPage(data).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render model not found page", "err", err)
	}
}

func modelPageUsername(r *http.Request) string {
	user := htmxauth.GetUser(r.Context())
	if user == nil {
		return ""
	}
	if user.PreferredUsername != "" {
		return user.PreferredUsername
	}
	return user.Name
}

func modelPagePartFromModel(m models.Model) pages.ModelPagePart {
	hardware := m.Hardware
	if len(hardware) == 0 {
		hardware = []string{"None"}
	}
	return pages.ModelPagePart{
		ID:           m.ID,
		Name:         m.Name,
		Family:       m.Family,
		Description:  m.Description,
		Quantity:     m.Quantity,
		QuantityNote: m.QuantityNote,
		Alternative:  m.Alternative,
		Reference:    m.Reference,
		Orientation:  m.Orientation,
		Supports:     m.Supports,
		Material:     m.Material,
		Hardware:     hardware,
		Href:         "/models/" + m.ID,
		STLURL:       modelassets.URL(m.ID + ".stl"),
		STLFileName:  models.STLFileName(m.ID),
	}
}

func modelPageParameters(params []models.Parameter) []pages.ModelParameterView {
	out := make([]pages.ModelParameterView, 0, len(params))
	for _, p := range params {
		out = append(out, pages.ModelParameterView{
			Name:    p.Name,
			Label:   p.Label,
			Measure: p.Measure,
			Unit:    p.Unit,
			Default: p.Default,
			Min:     p.Min,
			Max:     p.Max,
			Step:    p.Step,
			Mates:   modelPageMateNames(p.Mates),
		})
	}
	return out
}

func modelPageMateNames(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		name := id
		if mate, ok := models.ByID(id); ok && mate.Name != "" {
			name = mate.Name
		}
		names = append(names, name)
	}
	return names
}

func modelPageEnclosures() []pages.ModelPageEnclosure {
	enclosures := models.Enclosures()
	out := make([]pages.ModelPageEnclosure, 0, len(enclosures))
	for _, enclosure := range enclosures {
		parts := make([]pages.ModelPagePart, 0, len(enclosure.Models))
		families := make([]pages.ModelPageFamily, 0)
		for _, family := range enclosure.Families() {
			familyParts := make([]pages.ModelPagePart, 0, len(family.Models))
			for _, m := range family.Models {
				part := modelPagePartFromModel(m)
				familyParts = append(familyParts, part)
				parts = append(parts, part)
			}
			families = append(families, pages.ModelPageFamily{Name: family.Name, Models: familyParts})
		}
		out = append(out, pages.ModelPageEnclosure{
			ID:       enclosure.ID,
			Name:     enclosure.Name,
			Holds:    enclosure.Holds,
			Families: families,
			Models:   parts,
		})
	}
	return out
}

func modelPageEnclosureAndSiblings(id string) (pages.ModelPageEnclosure, []pages.ModelPagePart) {
	for _, enclosure := range models.Enclosures() {
		found := false
		siblings := make([]pages.ModelPagePart, 0, len(enclosure.Models))
		for _, family := range enclosure.Families() {
			for _, m := range family.Models {
				if m.ID == id {
					found = true
					continue
				}
				siblings = append(siblings, modelPagePartFromModel(m))
			}
		}
		if found {
			return pages.ModelPageEnclosure{ID: enclosure.ID, Name: enclosure.Name, Holds: enclosure.Holds}, siblings
		}
	}
	return pages.ModelPageEnclosure{}, nil
}
