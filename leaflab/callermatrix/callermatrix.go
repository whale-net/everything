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
)

// Callers are the caller kinds every surface exercises today.
func Callers() []CallerKind {
	return []CallerKind{Owner, Friend, FormerGrantee, Unrelated}
}

// NonOwnerCallers are the caller kinds that must never gain change access.
func NonOwnerCallers() []CallerKind {
	return []CallerKind{Friend, FormerGrantee, Unrelated}
}

// ShareKind is a kind of grant a surface must declare a shared-content rule for.
type ShareKind string

const (
	// BoardFriend is a view-only friend share of one board.
	BoardFriend ShareKind = "board-friend"
)

// ShareKinds are the share kinds implemented today. M16 adds admin support
// access; M17 adds household board and location shares.
func ShareKinds() []ShareKind {
	return []ShareKind{BoardFriend}
}
