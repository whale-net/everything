package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openai/openai-go/v2/option"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func newSynthesisTestClient(t *testing.T, h http.HandlerFunc) (*Client, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c := NewClient("test-key", srv.URL, option.WithHTTPClient(srv.Client()))
	return c, &hits
}

func assertSynthesisSpeechError(t *testing.T, err error, wantNotCharged bool, wantGen string, hits *int32) *SpeechError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	var se *SpeechError
	if !errors.As(err, &se) {
		t.Fatalf("expected *SpeechError, got %T: %v", err, err)
	}
	if se.NotCharged != wantNotCharged {
		t.Errorf("NotCharged = %v, want %v", se.NotCharged, wantNotCharged)
	}
	if wantGen == "" {
		if se.GenerationID != nil {
			t.Errorf("GenerationID = %q, want nil", *se.GenerationID)
		}
	} else if se.GenerationID == nil || *se.GenerationID != wantGen {
		t.Errorf("GenerationID = %v, want %q", se.GenerationID, wantGen)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Errorf("server saw %d requests, want 1", got)
	}
	return se
}

func TestSynthesizeSendsRequestAndReturnsAudio(t *testing.T) {
	const text = "This reply is read aloud."
	wantAudio := []byte("ID3-synthesized-mp3-audio-bytes-101")
	var gotPath, gotMethod string
	var gotBody map[string]any
	c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("X-Generation-Id", "gen-speech-101")
		w.Write(wantAudio)
	})

	res, err := c.Synthesize(context.Background(), SynthesisRequest{
		Model: "openai/gpt-4o-mini-tts",
		Voice: "alloy",
		Text:  text,
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Errorf("server saw %d requests, want 1", got)
	}
	if gotPath != "/audio/speech" {
		t.Errorf("path = %q, want /audio/speech", gotPath)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotBody["model"] != "openai/gpt-4o-mini-tts" {
		t.Errorf("model = %v", gotBody["model"])
	}
	if gotBody["input"] != text {
		t.Errorf("input = %v, want %q", gotBody["input"], text)
	}
	if gotBody["voice"] != "alloy" {
		t.Errorf("voice = %v, want alloy", gotBody["voice"])
	}
	if gotBody["response_format"] != "mp3" {
		t.Errorf("response_format = %v, want mp3", gotBody["response_format"])
	}
	for _, forbidden := range []string{"output_delivery", "timestamp_granularities", "stream_format", "provider"} {
		if _, ok := gotBody[forbidden]; ok {
			t.Errorf("request must not include %s", forbidden)
		}
	}
	if !bytes.Equal(res.Audio, wantAudio) {
		t.Errorf("Audio = %q, want %q", res.Audio, wantAudio)
	}
	if res.MimeType != "audio/mpeg" {
		t.Errorf("MimeType = %q, want audio/mpeg", res.MimeType)
	}
	if res.GenerationID == nil || *res.GenerationID != "gen-speech-101" {
		t.Errorf("GenerationID = %v, want gen-speech-101", res.GenerationID)
	}
}

func TestSynthesizeVoiceAndProviderFields(t *testing.T) {
	t.Run("empty voice omits voice and restriction off omits provider", func(t *testing.T) {
		var gotBody map[string]any
		c, _ := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write([]byte("audio"))
		})
		if _, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Text: "hi"}); err != nil {
			t.Fatalf("Synthesize: %v", err)
		}
		if _, ok := gotBody["voice"]; ok {
			t.Errorf("voice should be omitted when empty")
		}
		if _, ok := gotBody["provider"]; ok {
			t.Errorf("provider should be omitted when restriction is off")
		}
	})

	t.Run("restriction on sets provider.zdr", func(t *testing.T) {
		var gotBody map[string]any
		c, _ := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write([]byte("audio"))
		})
		if _, err := c.Synthesize(context.Background(), SynthesisRequest{
			Model: "m", Voice: "alloy", Text: "hi", RestrictProviders: true,
		}); err != nil {
			t.Fatalf("Synthesize: %v", err)
		}
		prov, _ := gotBody["provider"].(map[string]any)
		if prov["zdr"] != true {
			t.Errorf("provider.zdr = %v, want true", prov["zdr"])
		}
	})

	t.Run("policy rejection maps to NoQualifyingProvider with one request", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":{"message":"No endpoints found matching your data policy","code":404}}`))
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{
			Model: "m", Voice: "alloy", Text: "hi", RestrictProviders: true,
		})
		se := assertSynthesisSpeechError(t, err, true, "", hits)
		if !se.NoQualifyingProvider {
			t.Errorf("NoQualifyingProvider = false, want true")
		}
		if strings.Contains(err.Error(), "No endpoints found") {
			t.Errorf("error includes raw response body: %v", err)
		}
	})
}

func TestSynthesizeMissingGenerationHeader(t *testing.T) {
	c, _ := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("audio"))
	})
	res, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if res.GenerationID != nil {
		t.Errorf("GenerationID = %q, want nil", *res.GenerationID)
	}
}

func TestSynthesizeErrorClassification(t *testing.T) {
	t.Run("4xx", func(t *testing.T) {
		const secretMarker = "raw-body-secret-synth-4xx-3191"
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Generation-Id", "gen-4xx")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":{"message":"bad request ` + secretMarker + `"}}`))
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, true, "gen-4xx", hits)
		if strings.Contains(err.Error(), secretMarker) {
			t.Errorf("error includes raw response body: %v", err)
		}
	})

	t.Run("5xx", func(t *testing.T) {
		const secretMarker = "raw-body-secret-synth-5xx-8824"
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Generation-Id", "gen-5xx")
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":{"message":"upstream failure ` + secretMarker + `"}}`))
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "gen-5xx", hits)
		if strings.Contains(err.Error(), secretMarker) {
			t.Errorf("error includes raw response body: %v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write([]byte("late audio"))
		})
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := c.Synthesize(ctx, SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "", hits)
	})

	t.Run("dropped connection", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not support hijacking")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			conn.Close()
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "", hits)
	})

	t.Run("body cut short", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not support hijacking")
				return
			}
			conn, bufrw, err := hj.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			bufrw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: audio/mpeg\r\nX-Generation-Id: gen-cut\r\nContent-Length: 1000\r\n\r\nshort")
			bufrw.Flush()
			conn.Close()
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "gen-cut", hits)
	})

	t.Run("empty body on 200", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("X-Generation-Id", "gen-empty")
			w.WriteHeader(http.StatusOK)
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "gen-empty", hits)
	})

	t.Run("JSON body on 200", func(t *testing.T) {
		const secretMarker = "raw-body-secret-synth-json-5507"
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Generation-Id", "gen-json")
			w.Write([]byte(`{"error":{"message":"` + secretMarker + `"}}`))
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "gen-json", hits)
		if strings.Contains(err.Error(), secretMarker) {
			t.Errorf("error includes raw response body: %v", err)
		}
	})

	t.Run("non-audio content type on 200", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("X-Generation-Id", "gen-text")
			w.Write([]byte("not audio"))
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "gen-text", hits)
	})

	t.Run("body over size limit", func(t *testing.T) {
		c, hits := newSynthesisTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("X-Generation-Id", "gen-big")
			w.Write(make([]byte, synthesisMaxAudioBytes+1))
		})
		_, err := c.Synthesize(context.Background(), SynthesisRequest{Model: "m", Voice: "alloy", Text: "hi"})
		assertSynthesisSpeechError(t, err, false, "gen-big", hits)
	})
}

func TestSynthesizeDoesNotLeakTextOrAudio(t *testing.T) {
	const inputText = "secret spoken input words 5521"
	audio := []byte("ID3-secret-audio-marker-7742")
	b64 := base64.StdEncoding.EncodeToString(audio)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	otel.SetTracerProvider(tp)
	defer tp.Shutdown(context.Background())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("X-Generation-Id", "gen-leak")
		w.Write(audio)
	}))
	defer srv.Close()

	h := &captureHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	defer slog.SetDefault(prev)

	transport := otelhttp.NewTransport(srv.Client().Transport)
	c := NewClient("k", srv.URL, option.WithHTTPClient(&http.Client{Transport: transport}))
	res, err := c.Synthesize(context.Background(), SynthesisRequest{
		Model: "m", Voice: "alloy", Text: inputText,
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if !bytes.Equal(res.Audio, audio) {
		t.Fatalf("Audio = %q, want %q", res.Audio, audio)
	}

	spans := exporter.GetSpans()
	leaked := ""
	for _, rec := range h.records {
		leaked += rec
	}
	for _, sp := range spans {
		leaked += sp.Name
		for _, a := range sp.Attributes {
			leaked += fmt.Sprintf(" %v", a.Value.AsInterface())
		}
		leaked += fmt.Sprint(sp.Status)
	}
	if strings.Contains(leaked, inputText) {
		t.Errorf("input text leaked into logs or spans")
	}
	if strings.Contains(leaked, string(audio)) {
		t.Errorf("raw audio leaked into logs or spans")
	}
	if strings.Contains(leaked, b64) {
		t.Errorf("base64 audio leaked into logs or spans")
	}
}
