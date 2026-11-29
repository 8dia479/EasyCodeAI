package nim

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ModelInfo is one entry from the OpenAI-compatible GET /models endpoint.
type ModelInfo struct {
	ID      string `json:"id"`
	OwnedBy string `json:"owned_by"`
}

// modelsResponse is the wire shape of GET /models.
type modelsResponse struct {
	Data []ModelInfo `json:"data"`
}

// ListModels asks the endpoint which models it serves. This is what lets the
// picker show live availability instead of a hardcoded guess. It has no
// deadline of its own: the picker already loads in the background and shows
// the cached list, so a slow answer is harmless and a hard limit was only ever
// a way to hide a wrong address.
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("model list request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("model list rejected the API key (401)")
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("this endpoint does not expose /models")
	case resp.StatusCode >= 400:
		return nil, fmt.Errorf("model list failed: %s", strings.TrimSpace(string(body)))
	}

	var parsed modelsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("model list response is not valid JSON: %w", err)
	}
	out := make([]ModelInfo, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if strings.TrimSpace(m.ID) == "" {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// Ping checks that the endpoint answers at all. It is used by /connect so the
// user gets a definite "reachable / key rejected / unreachable" answer.
func (c *Client) Ping(ctx context.Context) (time.Duration, error) {

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	resp, err := c.http.Do(req)
	if err != nil {
		return time.Since(start), err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	elapsed := time.Since(start)

	switch resp.StatusCode {
	case http.StatusOK:
		return elapsed, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return elapsed, fmt.Errorf("endpoint reachable but the API key was rejected (%d)", resp.StatusCode)
	default:
		return elapsed, fmt.Errorf("endpoint answered with %d", resp.StatusCode)
	}
}
