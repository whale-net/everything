package fakes

import (
	"context"
	"errors"
	"net/http"
)

// errConversationRelayNotImplemented marks the fake's stub bodies, which land
// with the Implementation phase.
var errConversationRelayNotImplemented = errors.New("calling/fakes: ConversationRelay not implemented")

// ConversationRelayMessage is one JSON message on a ConversationRelay
// connection. Fields that only some message types carry are left nil. Raw is
// every field as received or sent, so tests can check that dropped fields are
// absent.
type ConversationRelayMessage struct {
	Type             string            `json:"type"`
	SessionID        string            `json:"sessionId,omitempty"`
	CallSID          string            `json:"callSid,omitempty"`
	From             string            `json:"from,omitempty"`
	To               string            `json:"to,omitempty"`
	CallerName       string            `json:"callerName,omitempty"`
	CustomParameters map[string]string `json:"customParameters,omitempty"`
	VoicePrompt      string            `json:"voicePrompt,omitempty"`
	Last             *bool             `json:"last,omitempty"`
	Token            string            `json:"token,omitempty"`
	Interruptible    *bool             `json:"interruptible,omitempty"`
	Digit            string            `json:"digit,omitempty"`
	Name             string            `json:"name,omitempty"`
	Description      string            `json:"description,omitempty"`
	Raw              map[string]any    `json:"-"`
}

// ConversationRelay is a fake Twilio ConversationRelay client for calling's
// tests. It connects over WebSocket as Twilio does, plays the messages Twilio
// sends and records every message calling sent.
type ConversationRelay struct {
	received []ConversationRelayMessage
}

// DialConversationRelay opens the fake ConversationRelay connection to url,
// carrying header as Twilio would. A refused or failed connection returns an
// error and no client.
func DialConversationRelay(ctx context.Context, url string, header http.Header) (*ConversationRelay, error) {
	_, _, _ = ctx, url, header
	return nil, errConversationRelayNotImplemented
}

// Send plays one message Twilio would send, such as setup, prompt, interrupt
// or error.
func (c *ConversationRelay) Send(msg ConversationRelayMessage) error {
	_, _ = c, msg
	return errConversationRelayNotImplemented
}

// Receive waits for the next message calling sent to Twilio.
func (c *ConversationRelay) Receive(ctx context.Context) (ConversationRelayMessage, error) {
	_, _ = c, ctx
	return ConversationRelayMessage{}, errConversationRelayNotImplemented
}

// Received returns a copy of every message calling sent so far.
func (c *ConversationRelay) Received() []ConversationRelayMessage {
	if c == nil {
		return nil
	}
	return append([]ConversationRelayMessage(nil), c.received...)
}

// Close closes the connection.
func (c *ConversationRelay) Close() error {
	_ = c
	return nil
}
