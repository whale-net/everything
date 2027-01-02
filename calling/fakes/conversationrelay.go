package fakes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/gorilla/websocket"
)

// errConversationRelayClosed means the connection is no longer open.
var errConversationRelayClosed = errors.New("calling/fakes: ConversationRelay connection closed")

// conversationRelayReceiveBuffer is how many incoming messages are held
// before the reader waits for Receive to catch up.
const conversationRelayReceiveBuffer = 256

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
	Value            string            `json:"value,omitempty"`
	Description      string            `json:"description,omitempty"`
	Raw              map[string]any    `json:"-"`
}

// ConversationRelay is a fake Twilio ConversationRelay client for calling's
// tests. It connects over WebSocket as Twilio does, plays the messages Twilio
// sends and records every message calling sent.
type ConversationRelay struct {
	conn *websocket.Conn

	writeMu sync.Mutex

	mu       sync.Mutex
	received []ConversationRelayMessage
	err      error

	in        chan ConversationRelayMessage
	closed    chan struct{}
	closeOnce sync.Once
}

// DialConversationRelay opens the fake ConversationRelay connection to url,
// carrying header as Twilio would. A refused or failed connection returns an
// error and no client.
func DialConversationRelay(ctx context.Context, url string, header http.Header) (*ConversationRelay, error) {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, header)
	if err != nil {
		return nil, err
	}
	c := &ConversationRelay{
		conn:   conn,
		in:     make(chan ConversationRelayMessage, conversationRelayReceiveBuffer),
		closed: make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// readLoop records every message calling sends and hands it to Receive.
func (c *ConversationRelay) readLoop() {
	defer close(c.in)
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			return
		}
		msg, err := decodeConversationRelayMessage(data)
		if err != nil {
			continue
		}
		c.mu.Lock()
		c.received = append(c.received, msg)
		c.mu.Unlock()
		select {
		case c.in <- msg:
		case <-c.closed:
			return
		}
	}
}

// decodeConversationRelayMessage parses one JSON message into the typed
// fields and Raw.
func decodeConversationRelayMessage(data []byte) (ConversationRelayMessage, error) {
	var msg ConversationRelayMessage
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return ConversationRelayMessage{}, err
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return ConversationRelayMessage{}, err
	}
	msg.Raw = raw
	return msg, nil
}

// encodeConversationRelayMessage builds the JSON for one message, adding any
// Raw fields the typed fields did not set.
func encodeConversationRelayMessage(msg ConversationRelayMessage) ([]byte, error) {
	typed, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(msg.Raw) == 0 {
		return typed, nil
	}
	fields := map[string]any{}
	if err := json.Unmarshal(typed, &fields); err != nil {
		return nil, err
	}
	for name, value := range msg.Raw {
		if _, exists := fields[name]; !exists {
			fields[name] = value
		}
	}
	return json.Marshal(fields)
}

// Send plays one message Twilio would send, such as setup, prompt, interrupt
// or error.
func (c *ConversationRelay) Send(msg ConversationRelayMessage) error {
	payload, err := encodeConversationRelayMessage(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.WriteMessage(websocket.TextMessage, payload)
}

// Receive waits for the next message calling sent to Twilio.
func (c *ConversationRelay) Receive(ctx context.Context) (ConversationRelayMessage, error) {
	select {
	case <-ctx.Done():
		return ConversationRelayMessage{}, ctx.Err()
	case msg, ok := <-c.in:
		if !ok {
			c.mu.Lock()
			err := c.err
			c.mu.Unlock()
			if err == nil {
				return ConversationRelayMessage{}, errConversationRelayClosed
			}
			return ConversationRelayMessage{}, err
		}
		return msg, nil
	}
}

// Received returns a copy of every message calling sent so far.
func (c *ConversationRelay) Received() []ConversationRelayMessage {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ConversationRelayMessage(nil), c.received...)
}

// Close closes the connection.
func (c *ConversationRelay) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		close(c.closed)
	})
	return c.conn.Close()
}
