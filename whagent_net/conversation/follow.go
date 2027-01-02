package conversation

import (
	"context"
	"errors"
)

// errFollowNotImplemented marks the Follow skeleton until its implementation lands.
var errFollowNotImplemented = errors.New("conversation: Follow not implemented")

// Follow waits until user's latest turn ends: a reply, a failure, or an ended
// session. It takes no session id. With no turn in flight it returns at once
// and opens no stream. Otherwise it follows the session through
// api.StreamEvents, closing that stream before it returns, and polls
// ReadTranscript when the stream is unavailable so the reply still arrives.
func (c *Client) Follow(ctx context.Context, user User) (TurnState, error) {
	return "", errFollowNotImplemented
}
