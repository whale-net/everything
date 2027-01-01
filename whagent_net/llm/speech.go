package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v2/option"
)

// TranscriptionRequest is one call to OpenRouter's speech-to-text endpoint.
type TranscriptionRequest struct {
	Model             string
	Audio             []byte
	Format            string
	RestrictProviders bool
}

// TranscriptionResult is the text and provider cost metadata from one
// transcription call. CostUSD is nil when the provider omitted usage or cost.
type TranscriptionResult struct {
	Text         string
	GenerationID *string
	CostUSD      *float64
}

// SpeechError reports a failed speech request. NotCharged is true only when
// the request never reached OpenRouter or was rejected before a provider ran
// (a 4xx rejection); timeouts, dropped connections and 5xx leave the outcome
// unknown. NoQualifyingProvider marks OpenRouter's "no endpoint matches the
// data policy" rejection under RestrictProviders.
type SpeechError struct {
	NotCharged           bool
	NoQualifyingProvider bool
	GenerationID         *string

	status int
	err    error
}

func (e *SpeechError) Error() string {
	if e.NoQualifyingProvider {
		return "llm: speech: no provider qualifies for the model under the restricted-provider setting"
	}
	if e.status != 0 {
		return fmt.Sprintf("llm: speech: provider request failed with status %d", e.status)
	}
	return "llm: speech: provider request failed: " + e.err.Error()
}

func (e *SpeechError) Unwrap() error { return e.err }

// SpeechAudioFormat maps a recording's MIME type to the format name
// OpenRouter's transcription endpoint expects, ignoring any parameters
// such as ";codecs=opus". Only the two formats Chrome and Safari produce
// are accepted; anything else is an error.
func SpeechAudioFormat(mimeType string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		return "", fmt.Errorf("llm: speech: unsupported audio type %q", mimeType)
	}
	switch mediaType {
	case "audio/webm":
		return "webm", nil
	case "audio/mp4":
		return "m4a", nil
	default:
		return "", fmt.Errorf("llm: speech: unsupported audio type %q", mediaType)
	}
}

type transcriptionInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

type transcriptionProvider struct {
	ZDR bool `json:"zdr"`
}

type transcriptionWireRequest struct {
	Model      string                  `json:"model"`
	InputAudio transcriptionInputAudio `json:"input_audio"`
	Provider   *transcriptionProvider  `json:"provider,omitempty"`
}

type transcriptionWireResponse struct {
	Text  string `json:"text"`
	Usage *struct {
		Seconds *float64 `json:"seconds"`
		Cost    *float64 `json:"cost"`
	} `json:"usage"`
}

// Transcribe sends one speech-to-text request to OpenRouter. Exactly one HTTP
// request is made per call so the caller's cost record matches what the
// provider charged. Audio, transcript and raw response bodies are never
// logged, traced or placed in an error.
func (c *Client) Transcribe(ctx context.Context, req TranscriptionRequest) (TranscriptionResult, error) {
	wire := transcriptionWireRequest{
		Model: req.Model,
		InputAudio: transcriptionInputAudio{
			Data:   base64.StdEncoding.EncodeToString(req.Audio),
			Format: req.Format,
		},
	}
	if req.RestrictProviders {
		wire.Provider = &transcriptionProvider{ZDR: true}
	}

	var httpResp *http.Response
	err := c.oa.Execute(ctx, http.MethodPost, "audio/transcriptions", wire, nil,
		option.WithMaxRetries(0),
		option.WithResponseInto(&httpResp),
	)
	if httpResp == nil {
		if err == nil {
			err = fmt.Errorf("no response")
		}
		return TranscriptionResult{}, &SpeechError{err: err}
	}
	defer httpResp.Body.Close()

	body, readErr := io.ReadAll(httpResp.Body)
	generationID := headerString(httpResp, "X-Generation-Id")

	if httpResp.StatusCode >= 400 {
		se := &SpeechError{
			NotCharged:           httpResp.StatusCode >= 400 && httpResp.StatusCode < 500,
			NoQualifyingProvider: isNoQualifyingProvider(statusBody(body)),
			GenerationID:         generationID,
			status:               httpResp.StatusCode,
		}
		return TranscriptionResult{}, se
	}
	if err != nil {
		return TranscriptionResult{}, &SpeechError{GenerationID: generationID, err: err}
	}
	if readErr != nil {
		return TranscriptionResult{}, &SpeechError{GenerationID: generationID, err: readErr}
	}

	// statusBody is used for the policy-rejection check only; the body is
	// never echoed into an error.
	var parsed transcriptionWireResponse
	if jerr := json.Unmarshal(body, &parsed); jerr != nil {
		return TranscriptionResult{}, &SpeechError{GenerationID: generationID, err: fmt.Errorf("could not decode response")}
	}

	result := TranscriptionResult{Text: parsed.Text, GenerationID: generationID}
	if parsed.Usage != nil && parsed.Usage.Cost != nil {
		cost := *parsed.Usage.Cost
		result.CostUSD = &cost
	}
	return result, nil
}

func headerString(resp *http.Response, key string) *string {
	v := resp.Header.Get(key)
	if v == "" {
		return nil
	}
	return &v
}

func isNoQualifyingProvider(body []byte) bool {
	return strings.Contains(strings.ToLower(string(body)), "data policy")
}

// statusBody returns the response body for inspection; it is never included
// in an error message.
func statusBody(body []byte) []byte {
	return body
}
