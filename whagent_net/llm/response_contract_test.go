package llm

import (
	"context"
	"strings"
	"testing"
)

func TestResponseModeBuffered(t *testing.T) {
	if ResponseModeDefault.Buffered() {
		t.Fatal("default response mode must not report buffered")
	}
	if !ResponseModeBuffered.Buffered() {
		t.Fatal("buffered response mode must report buffered")
	}
	if ResponseMode("unknown").Buffered() {
		t.Fatal("unknown response mode must not report buffered")
	}
}

func TestValidateResponseMode(t *testing.T) {
	for _, mode := range []ResponseMode{ResponseModeDefault, ResponseModeBuffered} {
		if err := validateResponseMode(mode); err != nil {
			t.Fatalf("validateResponseMode(%q) = %v, want nil", mode, err)
		}
	}
	err := validateResponseMode(ResponseMode("streaming"))
	if err == nil {
		t.Fatal("validateResponseMode(streaming) = nil, want error")
	}
	if !strings.Contains(err.Error(), "unsupported response mode") {
		t.Fatalf("error = %q, want unsupported response mode", err.Error())
	}
}

func TestCompleteBufferedRequestsNonStreaming(t *testing.T) {
	stub := &stubTransport{body: completeFixture}
	client := newStubClient(stub)

	if _, err := client.Complete(context.Background(), Request{
		Model:        "openai/gpt-4o",
		Messages:     []Message{{Role: RoleUser, Content: "hi"}},
		ResponseMode: ResponseModeBuffered,
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	stream, ok := stub.lastBody["stream"].(bool)
	if !ok || stream {
		t.Fatalf("request stream = %#v, want false", stub.lastBody["stream"])
	}
}

func TestCompleteRejectsUnknownResponseModeBeforeSending(t *testing.T) {
	stub := &stubTransport{body: completeFixture}
	client := newStubClient(stub)

	_, err := client.Complete(context.Background(), Request{
		Model:        "openai/gpt-4o",
		Messages:     []Message{{Role: RoleUser, Content: "hi"}},
		ResponseMode: ResponseMode("streaming"),
	})
	if err == nil {
		t.Fatal("Complete with unknown response mode = nil error, want error")
	}
	if !strings.Contains(err.Error(), "unsupported response mode") {
		t.Fatalf("error = %q, want unsupported response mode", err.Error())
	}
	if stub.lastRequest != nil {
		t.Fatal("unknown response mode must not reach the provider")
	}
}

func TestCompleteDefaultModeDoesNotEnableStreaming(t *testing.T) {
	stub := &stubTransport{body: completeFixture}
	client := newStubClient(stub)

	if _, err := client.Complete(context.Background(), Request{
		Model:        "openai/gpt-4o",
		Messages:     []Message{{Role: RoleUser, Content: "hi"}},
		ResponseMode: ResponseModeDefault,
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if stream, ok := stub.lastBody["stream"].(bool); ok && stream {
		t.Fatal("default mode must not force streaming on")
	}
}
