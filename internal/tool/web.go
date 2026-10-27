package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/core"
)

// The two web tools call the DeepSeek Search and Fetch APIs, which share the
// chat API's bearer auth but live under /v1/tools.

const (
	// defaultWebBaseURL is used when the configured base URL is empty.
	defaultWebBaseURL = "https://api.deepseek.com"
	// maxWebBytes caps one response body. The agent truncates to the tool budget
	// afterwards; this cap keeps a large page from being buffered first.
	maxWebBytes = 4 << 20
	// webHeaderTimeout bounds the wait for response headers. The call itself is
	// bounded by the agent's per-call timeout.
	webHeaderTimeout = 60 * time.Second
)

// Config wires the web tools to an endpoint. The zero value fails the tools
// with a configuration error rather than calling out without a key.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

// webClient is the shared client for both web tools.
var webClient = &http.Client{
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: webHeaderTimeout,
	},
}

// Search finds web pages for a query.
type Search struct{ cfg Config }

// Name implements Tool.
func (Search) Name() string { return "search" }

// Schema implements Tool.
func (s Search) Schema() core.Schema {
	return core.Schema{
		Name:        s.Name(),
		Description: "Search the web. Returns ranked results with a summary and optionally the page content. The query supports site:, -site:, -term, \"exact phrase\", lang:, after: and before:.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "description": "Search query, 1 to 128 characters. Supports operators such as site:github.com, -site:example.com, \"exact phrase\", lang:zh,en, after:2025 and before:2026."},
    "count": {"type": "integer", "description": "Number of results to return, 1 to 50. Default 10."},
    "need_content": {"type": "boolean", "description": "Also return the page content of each result. Default false."}
  },
  "required": ["query"]
}`),
	}
}

type searchArgs struct {
	Query       string `json:"query"`
	Count       int    `json:"count"`
	NeedContent bool   `json:"need_content"`
}

type searchRequest struct {
	Query       string `json:"query"`
	Count       int    `json:"count,omitempty"`
	NeedContent bool   `json:"need_content,omitempty"`
}

type searchResponse struct {
	Results []searchResult `json:"results"`
}

type searchResult struct {
	RerankScore float64 `json:"rerank_score"`
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Summary     string  `json:"summary"`
	Content     string  `json:"content"`
	SiteName    *string `json:"site_name"`
	Date        *string `json:"date"`
}

// Run implements Tool.
func (s Search) Run(ctx context.Context, args json.RawMessage) (string, error) {
	a, err := decode[searchArgs]("search", args)
	if err != nil {
		return "", err
	}
	if a.Query == "" {
		return "", required("search", "query")
	}

	var resp searchResponse
	req := searchRequest{Query: a.Query, Count: a.Count, NeedContent: a.NeedContent}
	if err := s.cfg.post(ctx, "/v1/tools/search", req, &resp); err != nil {
		return "", fmt.Errorf("search: %w", err)
	}

	return formatResults(resp.Results), nil
}

func formatResults(results []searchResult) string {
	if len(results) == 0 {
		return "[tau: search returned no results]\n"
	}

	blocks := make([]string, 0, len(results))
	for i, r := range results {
		var b strings.Builder
		fmt.Fprintf(&b, "%d. %s\n%s\n", i+1, oneLine(r.Title), r.URL)

		meta := []string{fmt.Sprintf("score %g", r.RerankScore)}
		if r.SiteName != nil && *r.SiteName != "" {
			meta = append(meta, *r.SiteName)
		}
		if r.Date != nil && *r.Date != "" {
			meta = append(meta, *r.Date)
		}
		b.WriteString(strings.Join(meta, " · "))
		b.WriteString("\n")

		if r.Summary != "" {
			b.WriteString(r.Summary)
			b.WriteString("\n")
		}
		if r.Content != "" {
			b.WriteString("\n")
			b.WriteString(r.Content)
			if !strings.HasSuffix(r.Content, "\n") {
				b.WriteString("\n")
			}
		}
		blocks = append(blocks, b.String())
	}

	return strings.Join(blocks, "\n")
}

// Fetch retrieves one web page as Markdown.
type Fetch struct{ cfg Config }

// Name implements Tool.
func (Fetch) Name() string { return "fetch" }

// Schema implements Tool.
func (f Fetch) Schema() core.Schema {
	return core.Schema{
		Name:        f.Name(),
		Description: "Fetch one web page and return its content as Markdown.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "url": {"type": "string", "description": "The http or https URL to fetch."}
  },
  "required": ["url"]
}`),
	}
}

type fetchArgs struct {
	URL string `json:"url"`
}

type fetchResponse struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// Run implements Tool.
func (f Fetch) Run(ctx context.Context, args json.RawMessage) (string, error) {
	a, err := decode[fetchArgs]("fetch", args)
	if err != nil {
		return "", err
	}
	if a.URL == "" {
		return "", required("fetch", "url")
	}
	if err := checkURL(a.URL); err != nil {
		return "", fmt.Errorf("fetch: %w", err)
	}

	var resp fetchResponse
	if err := f.cfg.post(ctx, "/v1/tools/fetch", fetchArgs{URL: a.URL}, &resp); err != nil {
		return "", fmt.Errorf("fetch: %w", err)
	}
	if strings.TrimSpace(resp.Content) == "" {
		return "", fmt.Errorf("fetch: %s returned no content", a.URL)
	}

	if !strings.HasSuffix(resp.Content, "\n") {
		return resp.Content + "\n", nil
	}

	return resp.Content, nil
}

func checkURL(raw string) error {
	if len(raw) > 8192 {
		return errors.New("url is longer than 8192 characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("url must use http or https")
	}
	if u.Host == "" {
		return errors.New("url has no host")
	}
	if u.User != nil {
		return errors.New("url must not contain a username or password")
	}

	return nil
}

// post sends one JSON request to the web API and decodes the JSON reply. A
// non-200 status becomes a webError carrying the API's message.
func (c Config) post(ctx context.Context, path string, body, out any) error {
	if c.APIKey == "" {
		return errors.New("no API key configured")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}

	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = defaultWebBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	client := c.HTTPClient
	if client == nil {
		client = webClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWebBytes+1))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if len(data) > maxWebBytes {
		return fmt.Errorf("response is larger than %d bytes", maxWebBytes)
	}

	if resp.StatusCode != http.StatusOK {
		return &webError{Status: resp.StatusCode, Message: errorMessage(data)}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	return nil
}

// webError is a non-200 response from the web API.
type webError struct {
	Status  int
	Message string
}

func (e *webError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}

	return fmt.Sprintf("%d: %s", e.Status, msg)
}

// errorMessage pulls the message out of the API's OpenAI-shaped error body,
// falling back to the raw body.
func errorMessage(data []byte) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &body) == nil && body.Error.Message != "" {
		return body.Error.Message
	}

	return oneLine(string(data))
}
