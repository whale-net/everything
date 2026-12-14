package enrolment

import (
	"regexp"
	"testing"
)

func TestGenerate_ShapeAndUniqueness(t *testing.T) {
	re := regexp.MustCompile(`^[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{5}-[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{5}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		c, err := Generate()
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(c) {
			t.Fatalf("code %q has the wrong shape", c)
		}
		seen[c] = true
	}
	if len(seen) < 199 {
		t.Fatalf("expected near-unique codes, got %d distinct of 200", len(seen))
	}
}

func TestNormalize_MatchesTypedForms(t *testing.T) {
	for _, in := range []string{"abcde-fghjk", " ABCDE FGHJK\n", "abcdefghjk", "AbCdE-fGhJk"} {
		if got := Normalize(in); got != "ABCDEFGHJK" {
			t.Errorf("Normalize(%q) = %q", in, got)
		}
	}
}

func TestHashes_NoPlaintextAndStable(t *testing.T) {
	lookup, stored := hashes("ABCDEFGHJK")
	l2, s2 := hashes("ABCDEFGHJK")
	if lookup != l2 || stored != s2 {
		t.Fatal("hashes are not deterministic")
	}
	for _, s := range []string{lookup, stored} {
		if regexp.MustCompile(`ABCDE`).MatchString(s) {
			t.Fatalf("stored form %q contains plaintext", s)
		}
	}
	if _, other := hashes("ABCDEFGHJM"); other == stored {
		t.Fatal("different codes must hash differently")
	}
	if l, s := hashes("AB"); l != "" || s != "" {
		t.Fatal("short input must yield no hash")
	}
}
