package callermatrix

import "testing"

func TestCallers_CoverEveryKindOnce(t *testing.T) {
	seen := map[CallerKind]bool{}
	for _, k := range Callers() {
		if seen[k] {
			t.Errorf("caller kind %q appears twice", k)
		}
		seen[k] = true
	}
	for _, want := range []CallerKind{Owner, Friend, FormerGrantee, Unrelated} {
		if !seen[want] {
			t.Errorf("caller matrix is missing %q", want)
		}
	}
	if len(Callers()) != 4 {
		t.Fatalf("Callers() = %v, want 4 kinds", Callers())
	}
	for _, k := range NonOwnerCallers() {
		if k == Owner {
			t.Errorf("NonOwnerCallers includes owner")
		}
	}
	if len(ShareKinds()) == 0 {
		t.Fatal("ShareKinds is empty")
	}
	var hasSupport bool
	for _, k := range ShareKinds() {
		if k == SupportAccess {
			hasSupport = true
		}
	}
	if !hasSupport {
		t.Error("ShareKinds is missing SupportAccess")
	}
}

func TestSupportCallers_CoverEveryKindOnce(t *testing.T) {
	seen := map[CallerKind]bool{}
	for _, k := range SupportCallers() {
		if seen[k] {
			t.Errorf("support caller kind %q appears twice", k)
		}
		seen[k] = true
	}
	for _, want := range []CallerKind{SupportActive, SupportEnded, SupportOtherUser, SupportNone} {
		if !seen[want] {
			t.Errorf("support caller matrix is missing %q", want)
		}
	}
	if len(SupportCallers()) != 4 {
		t.Fatalf("SupportCallers() = %v, want 4 kinds", SupportCallers())
	}
}
