package callermatrix

import (
	"slices"
	"testing"
)

var everyCaller = []CallerKind{
	Owner, HouseholdMember, LocationViewer, Friend, FormerMember, FormerGrantee, Unrelated,
}

func TestCallers_CoverEveryKindOnce(t *testing.T) {
	seen := map[CallerKind]bool{}
	for _, k := range Callers() {
		if seen[k] {
			t.Errorf("caller kind %q appears twice", k)
		}
		seen[k] = true
	}
	for _, want := range everyCaller {
		if !seen[want] {
			t.Errorf("caller matrix is missing %q", want)
		}
	}
	if len(Callers()) != len(everyCaller) {
		t.Fatalf("Callers() = %v, want %d kinds", Callers(), len(everyCaller))
	}
	for _, k := range NonOwnerCallers() {
		if k == Owner {
			t.Errorf("NonOwnerCallers includes owner")
		}
		if !seen[k] {
			t.Errorf("NonOwnerCallers names unknown kind %q", k)
		}
	}
	if len(NonOwnerCallers()) != len(everyCaller)-1 {
		t.Errorf("NonOwnerCallers = %v, want every kind but owner", NonOwnerCallers())
	}
	for _, former := range FormerCallers() {
		if former != FormerMember && former != FormerGrantee {
			t.Errorf("FormerCallers names %q, want only former member and grantee", former)
		}
	}
	if !slices.Equal(FormerCallers(), []CallerKind{FormerMember, FormerGrantee}) {
		t.Errorf("FormerCallers = %v, want former member and grantee", FormerCallers())
	}
}

func TestShareKinds_CoverEveryKindOnce(t *testing.T) {
	seen := map[ShareKind]bool{}
	for _, k := range ShareKinds() {
		if seen[k] {
			t.Errorf("share kind %q appears twice", k)
		}
		seen[k] = true
	}
	for _, want := range []ShareKind{BoardFriend, BoardHousehold, LocationHousehold, SupportAccess} {
		if !seen[want] {
			t.Errorf("ShareKinds is missing %q", want)
		}
	}
	if len(ShareKinds()) != 4 {
		t.Fatalf("ShareKinds() = %v, want 4 kinds", ShareKinds())
	}
	if !slices.Equal(HouseholdShareKinds(), []ShareKind{BoardHousehold, LocationHousehold}) {
		t.Errorf("HouseholdShareKinds = %v, want board and location household shares", HouseholdShareKinds())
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
