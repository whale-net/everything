package modelassets

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"

	"github.com/whale-net/everything/leaflab/models"
)

const contentTypeJSON = "application/json; charset=utf-8"

// ScadBundle is one model's script sources and parameter declarations,
// carrying relative include paths so they resolve in the engine's filesystem.
type ScadBundle struct {
	Main       string             `json:"main"`
	Files      map[string]string  `json:"files"`
	Parameters []models.Parameter `json:"parameters"`
}

func scadBundleAssetName(modelID string) string {
	return modelID + ".scad.json"
}

// scadBundle reads the model's script and dependency tree from scripts and
// returns its JSON bundle.
func scadBundle(scripts fs.FS, model models.Model) ([]byte, error) {
	paths := append([]string{model.ScriptPath}, model.ScriptDeps...)
	files := make(map[string]string, len(paths))
	for _, p := range paths {
		data, err := fs.ReadFile(scripts, p)
		if err != nil {
			return nil, fmt.Errorf("scad bundle %s: %w", model.ID, err)
		}
		files[p] = string(data)
	}
	params := model.Parameters
	if params == nil {
		params = []models.Parameter{}
	}
	bundle := ScadBundle{
		Main:       model.ScriptPath,
		Files:      files,
		Parameters: params,
	}
	return json.Marshal(bundle)
}

func scadBundleAssets() []Asset {
	scripts := models.Scripts()
	var list []Asset
	for _, enclosure := range models.Enclosures() {
		for _, model := range enclosure.Models {
			data, err := scadBundle(scripts, model)
			if err != nil {
				panic("modelassets: " + err.Error())
			}
			list = append(list, Asset{
				Name:        scadBundleAssetName(model.ID),
				ContentType: contentTypeJSON,
				Data:        data,
			})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}
