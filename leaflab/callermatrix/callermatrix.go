// Package callermatrix names the caller kinds and share kinds the sharing
// access tests enumerate for every API method, web UI route, agent tool and
// export path. New kinds (M16 admin support, M17 household and location
// shares) are added here and to each surface's access registry.
package callermatrix

// CallerKind is one relationship between a caller and an owner's thing.
type CallerKind string

const (
	// Owner owns the thing.
	Owner CallerKind = "owner"
	// HouseholdMember is a current member of the owner's household holding an
	// open household share of the owner's board (help-run) and, when the
	// scenario shares it, of the owner's location.
	HouseholdMember CallerKind = "household-member"
	// LocationViewer is a current member of the owner's household reached only
	// through an open household share of the owner's location.
	LocationViewer CallerKind = "location-viewer"
	// Friend holds an open view-only board share.
	Friend CallerKind = "friend"
	// FormerMember was in the owner's household and its membership and shares
	// have ended.
	FormerMember CallerKind = "former-member"
	// FormerGrantee held a share that has since ended.
	FormerGrantee CallerKind = "former-grantee"
	// Unrelated is another signed-in user with no share.
	Unrelated CallerKind = "unrelated"

	// SupportActive is an admin holding an active support access for the
	// content's owner.
	SupportActive CallerKind = "support-active"
	// SupportEnded is an admin whose support access has ended or expired.
	SupportEnded CallerKind = "support-ended"
	// SupportOtherUser is an admin holding a support access for someone else.
	SupportOtherUser CallerKind = "support-other-user"
	// SupportNone is an admin with no support access at all.
	SupportNone CallerKind = "support-none"
)

// Callers are the caller kinds every surface exercises today.
func Callers() []CallerKind {
	return []CallerKind{Owner, HouseholdMember, LocationViewer, Friend, FormerMember, FormerGrantee, Unrelated}
}

// NonOwnerCallers are the caller kinds that must never gain owner-only access
// or a change right the owner alone keeps.
func NonOwnerCallers() []CallerKind {
	return []CallerKind{HouseholdMember, LocationViewer, Friend, FormerMember, FormerGrantee, Unrelated}
}

// FormerCallers held a grant that has ended and must see the item as
// nonexistent with any credential they still hold.
func FormerCallers() []CallerKind {
	return []CallerKind{FormerMember, FormerGrantee}
}

// SupportCallers are the admin support-access states every surface exercises.
func SupportCallers() []CallerKind {
	return []CallerKind{SupportActive, SupportEnded, SupportOtherUser, SupportNone}
}

// ShareKind is a kind of grant a surface must declare a shared-content rule for.
type ShareKind string

const (
	// BoardFriend is a view-only friend share of one board.
	BoardFriend ShareKind = "board-friend"
	// BoardHousehold is a help-run household share of one board.
	BoardHousehold ShareKind = "board-household"
	// LocationHousehold is a view-only household share of one location and
	// the owner's locations and sensors beneath it.
	LocationHousehold ShareKind = "location-household"
	// SupportAccess is a timed, view-only admin support access.
	SupportAccess ShareKind = "support-access"
)

// ShareKinds are the share kinds implemented today.
func ShareKinds() []ShareKind {
	return []ShareKind{BoardFriend, BoardHousehold, LocationHousehold, SupportAccess}
}

// HouseholdShareKinds are the household share kinds a caller matrix exercises
// for both boards and locations.
func HouseholdShareKinds() []ShareKind {
	return []ShareKind{BoardHousehold, LocationHousehold}
}
