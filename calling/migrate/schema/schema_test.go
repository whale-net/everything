package schema

import "testing"

// TestMigrationsEmbedResolves asserts the embedded migrations FS resolves
// and holds the first migration's up and down files.
func TestMigrationsEmbedResolves(t *testing.T) {
	entries, err := Migrations.ReadDir(Dir)
	if err != nil {
		t.Fatalf("Migrations.ReadDir(%q) failed: %v", Dir, err)
	}
	if len(entries) < 2 {
		t.Fatalf("Migrations.ReadDir(%q) returned %d entries, want at least the 001 up and down files", Dir, len(entries))
	}
}
