package pages

import "testing"

func TestSharingPagesScaffoldDeclared(t *testing.T) {
	_ = Sharing
	_ = SharedWithMeSection
	_ = SharedByMeSection
	_ = BoardSharePanel
}
