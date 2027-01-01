package llm

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v2/option"
)

// synthesisMaxAudioBytes caps how much audio one synthesis response may carry.
const synthesisMaxAudioBytes = 16 << 20

// SynthesisRequest is one call to OpenRouter's text-to-speech endpoint.
type SynthesisRequest struct {
	Model             string
	Voice             string
	Text              string
	RestrictProviders bool
}

// SynthesisResult is the generated audio and the generation metadata of one
// synthesis call. GenerationID is nil when OpenRouter sent no header.
type SynthesisResult struct {
	Audio        []byte
	MimeType     string
	GenerationID *string
}

type synthesisProvider struct {
	ZDR bool `json:"zdr"`
}

type synthesisWireRequest struct {
	Model          string             `json:"model"`
	Input          string             `json:"input"`
	Voice          string             `json:"voice,omitempty"`
	ResponseFormat string             `json:"response_format"`
	Provider       *synthesisProvider `json:"provider,omitempty"`
}

// Synthesize sends one text-to-speech request to OpenRouter and returns the
// audio. Exactly one HTTP request is made per call, so the caller's cost
// record matches what the provider charged. Input text, audio and raw
// response bodies are never logged, traced or placed in an error.
func (c *Client) Synthesize(ctx context.Context, req SynthesisRequest) (SynthesisResult, error) {
	wire := synthesisWireRequest{
		Model:          req.Model,
		Input:          req.Text,
		Voice:          req.Voice,
		ResponseFormat: "mp3",
	}
	if req.RestrictProviders {
		wire.Provider = &synthesisProvider{ZDR: true}
	}

	var httpResp *http.Response
	err := c.oa.Execute(ctx, http.MethodPost, "audio/speech", wire, nil,
		option.WithMaxRetries(0),
		option.WithResponseInto(&httpResp),
	)
	if httpResp == nil {
		if err == nil {
			err = fmt.Errorf("no response")
		}
		return SynthesisResult{}, &SpeechError{err: err}
	}
	defer httpResp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(httpResp.Body, synthesisMaxAudioBytes+1))
	generationID := headerString(httpResp, "X-Generation-Id")

	if httpResp.StatusCode >= 400 {
		return SynthesisResult{}, &SpeechError{
			NotCharged:           httpResp.StatusCode < 500,
			NoQualifyingProvider: isNoQualifyingProvider(body),
			GenerationID:         generationID,
			status:               httpResp.StatusCode,
		}
	}
	if err != nil {
		return SynthesisResult{}, &SpeechError{GenerationID: generationID, err: err}
	}
	if readErr != nil {
		return SynthesisResult{}, &SpeechError{GenerationID: generationID, err: fmt.Errorf("could not read the audio response")}
	}
	if len(body) > synthesisMaxAudioBytes {
		return SynthesisResult{}, &SpeechError{
			GenerationID: generationID,
			err:          fmt.Errorf("audio response exceeds the size limit"),
		}
	}
	if len(body) == 0 {
		return SynthesisResult{}, &SpeechError{GenerationID: generationID, err: fmt.Errorf("audio response was empty")}
	}
	mediaType, _, ctErr := mime.ParseMediaType(httpResp.Header.Get("Content-Type"))
	if ctErr != nil || !strings.HasPrefix(mediaType, "audio/") {
		return SynthesisResult{}, &SpeechError{
			GenerationID: generationID,
			err:          fmt.Errorf("response was not audio"),
		}
	}
	return SynthesisResult{Audio: body, MimeType: mediaType, GenerationID: generationID}, nil
}
