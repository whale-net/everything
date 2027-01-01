// Package modelassets owns the versioned, self-hosted asset registry served
// to the LeafLab models pages.
package modelassets

// Asset is one file served under /models/assets/{version}/{name}. Component
// is empty for first-party files and names the third-party component
// otherwise (for example "daisyui").
type Asset struct {
	Name        string
	ContentType string
	Component   string
	Data        []byte
}

// All returns every asset in the registry.
func All() []Asset {
	return nil
}

// Lookup returns the asset named name for version, or false when the
// version is unknown or outdated, or the name is unknown.
func Lookup(version, name string) (Asset, bool) {
	return Asset{}, false
}

// Version returns the content-derived bundle version for the registry.
func Version() string {
	return ""
}

// URL returns the versioned URL for name.
func URL(name string) string {
	return ""
}
