package modelassets

import "testing"

func TestRegistryAPIExists(t *testing.T) {
	_ = All()
	_, _ = Lookup("", "")
	_ = Version()
	_ = URL("")
}
