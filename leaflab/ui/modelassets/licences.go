package modelassets

import _ "embed"

// Component is one third-party component shipped on the models pages,
// with the licence notice and full licence text the page must show.
type Component struct {
	ID          string
	Name        string
	Version     string
	Copyright   string
	LicenceName string
	LicenceText string
	// VersionBestKnown marks a Version upstream does not pin.
	VersionBestKnown bool
	// SHA256 hashes SHA256Subject; ServedWASMSHA256 hashes the served file.
	SHA256           string
	SHA256Subject    string
	ServedWASMSHA256 string
	SourceLinks      []SourceLink
}

//go:embed licences/three/LICENSE.txt
var threeLicenceText string

//go:embed licences/daisyui/LICENSE.txt
var daisyUiLicenceText string

//go:embed licences/tailwindcss/LICENSE.txt
var tailwindLicenceText string

// Components returns every third-party component shipped on the models
// pages, in stable order.
func Components() []Component {
	return append(baseComponents(), engineComponents()...)
}

func baseComponents() []Component {
	return []Component{
		{
			ID:          "daisyui",
			Name:        "daisyUI",
			Version:     daisyUIVersionPinned,
			Copyright:   "Copyright (c) 2020 Pouya Saadeghi",
			LicenceName: "MIT License",
			LicenceText: daisyUiLicenceText,
		},
		{
			ID:          "tailwindcss",
			Name:        "Tailwind CSS",
			Version:     tailwindVersionPinned,
			Copyright:   "Copyright (c) Tailwind Labs, Inc.",
			LicenceName: "MIT License",
			LicenceText: tailwindLicenceText,
		},
		{
			ID:          "three",
			Name:        "three.js",
			Version:     threeVersionPinned,
			Copyright:   "Copyright © 2010-2025 three.js authors",
			LicenceName: "MIT License",
			LicenceText: threeLicenceText,
		},
	}
}
