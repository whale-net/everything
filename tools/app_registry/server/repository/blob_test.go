package repository

import (
	"errors"
	"strings"
	"testing"
)

func TestParseDigest(t *testing.T) {
	hex := strings.Repeat("ab", 32)
	if _, err := ParseDigest("sha256:" + hex); err != nil {
		t.Fatalf("valid digest rejected: %v", err)
	}
	for _, bad := range []string{
		"", hex, "sha512:" + hex, "SHA256:" + hex,
		"sha256:" + strings.ToUpper(hex), "sha256:" + hex[:63], "sha256:" + hex + "0", "sha256:" + hex[:63] + "g",
	} {
		if _, err := ParseDigest(bad); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ParseDigest(%q) err = %v, want ErrInvalidArgument", bad, err)
		}
	}
}

func TestCASKey_DerivedOnlyFromDigest(t *testing.T) {
	hex := strings.Repeat("0f", 32)
	got, err := CASKey("sha256:" + hex)
	if err != nil || got != "blobs/sha256/"+hex {
		t.Fatalf("CASKey = %q, %v", got, err)
	}
	if _, err := CASKey("sha256:XYZ"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("CASKey invalid err = %v", err)
	}
}
