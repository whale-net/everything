package modelassets

// Component is one third-party component shipped on the models pages,
// with the licence notice and full licence text the page must show.
type Component struct {
	ID          string
	Name        string
	Version     string
	Copyright   string
	LicenceName string
	LicenceText string
}

// Components returns every third-party component shipped on the models
// pages, in stable order.
func Components() []Component {
	return nil
}
