package models

import (
	"embed"
	"io/fs"
)

//go:embed leaflab-*.stl scripts
var packaged embed.FS

// STL returns the packaged default STL bytes for id.
func STL(id string) ([]byte, bool) {
	if _, ok := ByID(id); !ok {
		return nil, false
	}
	data, err := packaged.ReadFile(STLFileName(id))
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

// Scripts returns the packaged .scad tree, rooted where relative include and
// use paths resolve.
func Scripts() fs.FS {
	sub, err := fs.Sub(packaged, "scripts")
	if err != nil {
		panic(err)
	}
	return sub
}
