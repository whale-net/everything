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
	// Friend holds an open view-only board share.
	Friend CallerKind = "friend"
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
	return []CallerKind{Owner, Friend, FormerGrantee, Unrelated}
}

// NonOwnerCallers are the caller kinds that must never gain change access.
func NonOwnerCallers() []CallerKind {
	return []CallerKind{Friend, FormerGrantee, Unrelated}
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
	// SupportAccess is a timed, view-only admin support access.
	SupportAccess ShareKind = "support-access"
)

// ShareKinds are the share kinds implemented today. M17 adds household board
// and location shares.
func ShareKinds() []ShareKind {
	return []ShareKind{BoardFriend, SupportAccess}
}
