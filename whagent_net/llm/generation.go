package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/openai/openai-go/v2/option"
)

// RateLimitError reports that OpenRouter answered with HTTP 429. RetryAfter
// carries the server's Retry-After delay, zero when the header was missing or
// unparseable.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("llm: rate limited (retry after %s)", e.RetryAfter)
	}
	return "llm: rate limited"
}

type generationCostResponse struct {
	Data *struct {
		TotalCost *float64 `json:"total_cost"`
	} `json:"data"`
}

// GenerationCost fetches the provider-reported total cost (USD) for a
// generation id from {OPENROUTER_BASE_URL}/generation?id=<id>. A nil cost with
// a nil error means not available yet: a 404, or a missing or null
// total_cost. A reported 0 is returned as 0. Rate limiting is a
// *RateLimitError carrying the Retry-After delay; other failures are plain
// errors that never include the response body.
func (c *Client) GenerationCost(ctx context.Context, generationID string) (*float64, error) {
	var httpResp *http.Response
	path := "generation?id=" + url.QueryEscape(generationID)
	err := c.oa.Execute(ctx, http.MethodGet, path, nil, nil,
		option.WithMaxRetries(0),
		option.WithResponseInto(&httpResp),
	)
	if httpResp == nil {
		if err == nil {
			err = fmt.Errorf("no response")
		}
		return nil, fmt.Errorf("llm: generation cost: %w", err)
	}
	defer httpResp.Body.Close()

	body, readErr := io.ReadAll(httpResp.Body)

	if httpResp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if httpResp.StatusCode == http.StatusTooManyRequests {
		return nil, &RateLimitError{RetryAfter: parseRetryAfter(httpResp.Header.Get("Retry-After"), time.Now())}
	}
	if httpResp.StatusCode >= 400 {
		return nil, fmt.Errorf("llm: generation cost: request failed with status %d", httpResp.StatusCode)
	}
	if err != nil {
		return nil, fmt.Errorf("llm: generation cost: %w", err)
	}
	if readErr != nil {
		return nil, fmt.Errorf("llm: generation cost: read response: %w", readErr)
	}

	var parsed generationCostResponse
	if jerr := json.Unmarshal(body, &parsed); jerr != nil {
		return nil, fmt.Errorf("llm: generation cost: could not decode response")
	}
	if parsed.Data == nil || parsed.Data.TotalCost == nil {
		return nil, nil
	}
	cost := *parsed.Data.TotalCost
	return &cost, nil
}

// parseRetryAfter reads an HTTP Retry-After value, either delay-seconds or an
// HTTP date, returning zero when absent or invalid.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}
