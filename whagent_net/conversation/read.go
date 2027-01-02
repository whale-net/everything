package conversation

import (
	"context"
	"errors"
)

// TurnState is the state of a user's latest accepted turn.
type TurnState string

const (
	// TurnPending means the latest turn is accepted and has no reply yet.
	TurnPending TurnState = "pending"
	// TurnComplete means the latest turn has a reply, or there is no turn.
	TurnComplete TurnState = "complete"
	// TurnFailed means the latest turn was capped or errored with no reply.
	TurnFailed TurnState = "failed"
)

// ErrUnavailable means whagent-net could not be read. Read never returns an
// empty Conversation in its place.
var ErrUnavailable = errors.New("conversation: whagent-net unavailable")

// ErrNotLinked means the user has no linked issuer and subject, so Read
// reads nothing.
var ErrNotLinked = errors.New("conversation: user has no linked identity")

// Message is one user or assistant message in a conversation. Host context is
// never a message.
type Message struct {
	Turn int32
	// Role is "user" or "assistant".
	Role string
	Text string
}

// Conversation is a user's conversation as the host may show it.
type Conversation struct {
	Messages []Message
	// Turn is the state of the latest accepted turn.
	Turn TurnState
	// Replaced is true when the user's session was replaced by a fresh one
	// and no turn has been accepted on the new one yet.
	Replaced bool
}

// Read returns user's conversation: the messages, the latest turn's state and
// Replaced. It takes no session id; the session comes from the user's Store
// record only.
//
// Scaffold stub; Implementation fills it in.
func (c *Client) Read(ctx context.Context, user User) (Conversation, error) {
	return Conversation{}, errors.New("conversation read: not implemented")
}
