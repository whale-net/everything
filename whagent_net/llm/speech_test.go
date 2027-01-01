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
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/openai/openai-go/v2/option"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func speechSample(t *testing.T, name string) []byte {
	t.Helper()
	path, err := runfiles.Rlocation("_main/whagent_net/llm/testdata/speech/" + name)
	if err != nil {
		t.Fatalf("resolve sample %s: %v", name, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample %s: %v", name, err)
	}
	return raw
}

func TestSpeechAudioFormat(t *testing.T) {
	cases := []struct {
		mime string
		want string
		ok   bool
	}{
		{"audio/webm;codecs=opus", "webm", true},
		{"audio/webm", "webm", true},
		{"audio/mp4", "m4a", true},
		{"audio/mp4; codecs=mp4a.40.2", "m4a", true},
		{"audio/x-unknown", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, err := SpeechAudioFormat(tc.mime)
		if tc.ok && err != nil {
			t.Errorf("SpeechAudioFormat(%q) unexpected error: %v", tc.mime, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("SpeechAudioFormat(%q) expected error, got %q", tc.mime, got)
		}
		if got != tc.want {
			t.Errorf("SpeechAudioFormat(%q) = %q, want %q", tc.mime, got, tc.want)
		}
	}
}

func TestTranscribeSendsSampleWithFormat(t *testing.T) {
	cases := []struct {
		file   string
		format string
	}{
		{"sample.webm", "webm"},
		{"sample.m4a", "m4a"},
	}
	for _, tc := range cases {
		t.Run(tc.format, func(t *testing.T) {
			audio := speechSample(t, tc.file)
			var gotBody map[string]any
			var gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &gotBody); err != nil {
					t.Errorf("request body is not JSON: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"text":"ok"}`))
			}))
			defer srv.Close()

			c := NewClient("test-key", srv.URL, option.WithHTTPClient(srv.Client()))
			_, err := c.Transcribe(context.Background(), TranscriptionRequest{
				Model:  "openai/whisper-large-v3",
				Audio:  audio,
				Format: tc.format,
			})
			if err != nil {
				t.Fatalf("Transcribe: %v", err)
			}
			if gotPath != "/audio/transcriptions" {
				t.Errorf("path = %q", gotPath)
			}
			inputAudio, _ := gotBody["input_audio"].(map[string]any)
			if inputAudio["format"] != tc.format {
				t.Errorf("input_audio.format = %v, want %s", inputAudio["format"], tc.format)
			}
			decoded, err := base64.StdEncoding.DecodeString(inputAudio["data"].(string))
			if err != nil {
				t.Fatalf("decode data: %v", err)
			}
			if !bytes.Equal(decoded, audio) {
				t.Errorf("decoded audio differs from sample")
			}
			if _, ok := gotBody["provider"]; ok {
				t.Errorf("provider should be omitted when restriction is off")
			}
			if _, ok := gotBody["source_url"]; ok {
				t.Errorf("request must not include source_url")
			}
		})
	}
}

func TestTranscribeRestrictProviders(t *testing.T) {
	t.Run("flag on sets zdr", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			json.Unmarshal(raw, &body)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"text":"ok"}`))
		}))
		defer srv.Close()
		c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
		if _, err := c.Transcribe(context.Background(), TranscriptionRequest{
			Model: "m", Audio: []byte("x"), Format: "webm", RestrictProviders: true,
		}); err != nil {
			t.Fatalf("Transcribe: %v", err)
		}
		prov, _ := body["provider"].(map[string]any)
		if prov["zdr"] != true {
			t.Errorf("provider.zdr = %v, want true", prov["zdr"])
		}
	})

	t.Run("policy rejection maps to NoQualifyingProvider", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":{"message":"No endpoints found matching your data policy","code":404}}`))
		}))
		defer srv.Close()
		c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
		_, err := c.Transcribe(context.Background(), TranscriptionRequest{
			Model: "m", Audio: []byte("x"), Format: "webm", RestrictProviders: true,
		})
		var se *SpeechError
		if !errors.As(err, &se) {
			t.Fatalf("expected SpeechError, got %v", err)
		}
		if !se.NoQualifyingProvider {
			t.Errorf("NoQualifyingProvider = false, want true")
		}
		if !se.NotCharged {
			t.Errorf("NotCharged = false want true for 4xx rejection")
		}
		if strings.Contains(err.Error(), "No endpoints found") {
			t.Errorf("error includes raw response body: %v", err)
		}
		if got := atomic.LoadInt32(&hits); got != 1 {
			t.Errorf("server saw %d requests, want 1 (no retry without restriction)", got)
		}
	})
}

func TestSpeechSamplesAreSmallGeneratedClips(t *testing.T) {
	cases := []struct {
		file  string
		magic []byte
	}{
		{"sample.webm", []byte{0x1a, 0x45, 0xdf, 0xa3}},
		{"sample.m4a", []byte("ftyp")},
	}
	for _, tc := range cases {
		raw := speechSample(t, tc.file)
		if len(raw) == 0 || len(raw) >= 50*1024 {
			t.Errorf("%s size = %d, want 1..50KB", tc.file, len(raw))
		}
		if tc.file == "sample.m4a" {
			if !bytes.Contains(raw[:min(len(raw), 64)], tc.magic) {
				t.Errorf("%s missing 'ftyp' box near start", tc.file)
			}
		} else if !bytes.HasPrefix(raw, tc.magic) {
			t.Errorf("%s missing EBML magic", tc.file)
		}
	}
}

func TestTranscribeCostAndGenerationID(t *testing.T) {
	cases := []struct {
		name       string
		header     string
		body       string
		wantCost   *float64
		wantGenSet bool
	}{
		{"value", "gen-123", `{"text":"hi","usage":{"seconds":1.5,"cost":0.00042}}`, ptrF(0.00042), true},
		{"zero cost", "gen-456", `{"text":"hi","usage":{"cost":0}}`, ptrF(0), true},
		{"missing usage", "gen-789", `{"text":"hi"}`, nil, true},
		{"missing cost", "", `{"text":"hi","usage":{"seconds":2}}`, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("X-Generation-Id", tc.header)
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
			res, err := c.Transcribe(context.Background(), TranscriptionRequest{
				Model: "m", Audio: []byte("x"), Format: "webm",
			})
			if err != nil {
				t.Fatalf("Transcribe: %v", err)
			}
			if res.Text != "hi" {
				t.Errorf("Text = %q", res.Text)
			}
			if (res.CostUSD == nil) != (tc.wantCost == nil) {
				t.Fatalf("CostUSD = %v, want %v", res.CostUSD, tc.wantCost)
			}
			if res.CostUSD != nil && *res.CostUSD != *tc.wantCost {
				t.Errorf("CostUSD = %v, want %v", *res.CostUSD, *tc.wantCost)
			}
			if (res.GenerationID != nil) != tc.wantGenSet {
				t.Errorf("GenerationID = %v, want set=%v", res.GenerationID, tc.wantGenSet)
			}
		})
	}
}

func ptrF(v float64) *float64 { return &v }

func TestTranscribeErrorClassification(t *testing.T) {
	// 4xx
	t.Run("4xx", func(t *testing.T) {
		hits := new(int32)
		const secretMarker = "raw-body-secret-4xx-9931"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(hits, 1)
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":{"message":"bad request ` + secretMarker + `"}}`))
		}))
		defer srv.Close()
		c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
		_, err := c.Transcribe(context.Background(), TranscriptionRequest{Model: "m", Audio: []byte("x"), Format: "webm"})
		var se *SpeechError
		if !errors.As(err, &se) {
			t.Fatalf("expected SpeechError, got %v", err)
		}
		if !se.NotCharged {
			t.Errorf("NotCharged = false, want true")
		}
		if strings.Contains(err.Error(), secretMarker) {
			t.Errorf("error includes raw response body: %v", err)
		}
		if got := atomic.LoadInt32(hits); got != 1 {
			t.Errorf("hits = %d, want 1", got)
		}
	})

	// 5xx
	t.Run("5xx", func(t *testing.T) {
		hits := new(int32)
		const secretMarker = "raw-body-secret-5xx-4417"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(hits, 1)
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":{"message":"upstream failure ` + secretMarker + `"}}`))
		}))
		defer srv.Close()
		c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
		_, err := c.Transcribe(context.Background(), TranscriptionRequest{Model: "m", Audio: []byte("x"), Format: "webm"})
		var se *SpeechError
		if !errors.As(err, &se) {
			t.Fatalf("expected SpeechError, got %v", err)
		}
		if se.NotCharged {
			t.Errorf("NotCharged = true, want false for 5xx")
		}
		if strings.Contains(err.Error(), secretMarker) {
			t.Errorf("error includes raw response body: %v", err)
		}
		if got := atomic.LoadInt32(hits); got != 1 {
			t.Errorf("hits = %d, want 1", got)
		}
	})

	// timeout
	t.Run("timeout", func(t *testing.T) {
		hits := new(int32)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(hits, 1)
			time.Sleep(300 * time.Millisecond)
			w.Write([]byte(`{"text":"late"}`))
		}))
		defer srv.Close()
		c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := c.Transcribe(ctx, TranscriptionRequest{Model: "m", Audio: []byte("x"), Format: "webm"})
		var se *SpeechError
		if !errors.As(err, &se) {
			t.Fatalf("expected SpeechError, got %v", err)
		}
		if se.NotCharged {
			t.Errorf("NotCharged = true, want false for timeout")
		}
		if got := atomic.LoadInt32(hits); got != 1 {
			t.Errorf("hits = %d, want 1", got)
		}
	})

	// dropped connection
	t.Run("dropped connection", func(t *testing.T) {
		hits := new(int32)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(hits, 1)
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
		}))
		defer srv.Close()
		c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
		_, err := c.Transcribe(context.Background(), TranscriptionRequest{Model: "m", Audio: []byte("x"), Format: "webm"})
		var se *SpeechError
		if !errors.As(err, &se) {
			t.Fatalf("expected SpeechError, got %v", err)
		}
		if se.NotCharged {
			t.Errorf("NotCharged = true, want false for dropped connection")
		}
		if got := atomic.LoadInt32(hits); got != 1 {
			t.Errorf("hits = %d, want 1", got)
		}
	})
}

type captureHandler struct {
	records []string
}

func (h *captureHandler) Enabled(ctx context.Context, l slog.Level) bool { return true }
func (h *captureHandler) Handle(ctx context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		return true
	})
	h.records = append(h.records, b.String())
	return nil
}
func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(name string) slog.Handler       { return h }

func TestTranscribeDecodeErrorOmitsBody(t *testing.T) {
	const rawBody = "not-json-secret-body-7721"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(rawBody))
	}))
	defer srv.Close()
	c := NewClient("k", srv.URL, option.WithHTTPClient(srv.Client()))
	_, err := c.Transcribe(context.Background(), TranscriptionRequest{Model: "m", Audio: []byte("x"), Format: "webm"})
	var se *SpeechError
	if !errors.As(err, &se) {
		t.Fatalf("expected SpeechError, got %v", err)
	}
	if strings.Contains(err.Error(), rawBody) {
		t.Errorf("decode error includes raw response body: %v", err)
	}
}

func TestTranscribeDoesNotLeakAudioOrTranscript(t *testing.T) {
	audio := speechSample(t, "sample.webm")
	b64 := base64.StdEncoding.EncodeToString(audio)
	const transcript = "secret spoken words 8421"

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	otel.SetTracerProvider(tp)
	defer tp.Shutdown(context.Background())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(fmt.Sprintf(`{"text":%q,"usage":{"cost":0.001}}`, transcript)))
	}))
	defer srv.Close()

	h := &captureHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	defer slog.SetDefault(prev)

	transport := otelhttp.NewTransport(srv.Client().Transport)
	c := NewClient("k", srv.URL, option.WithHTTPClient(&http.Client{Transport: transport}))
	res, err := c.Transcribe(context.Background(), TranscriptionRequest{
		Model: "m", Audio: audio, Format: "webm",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if res.Text != transcript {
		t.Fatalf("Text = %q", res.Text)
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
	if strings.Contains(leaked, transcript) {
		t.Errorf("transcript leaked into logs or spans")
	}
	if strings.Contains(leaked, b64) {
		t.Errorf("base64 audio leaked into logs or spans")
	}
	if strings.Contains(leaked, string(audio)) {
		t.Errorf("raw audio leaked into logs or spans")
	}
}
