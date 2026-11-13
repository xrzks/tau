package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/httpx"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// The two web tools call the DeepSeek Search and Fetch APIs, which share the
// chat API's bearer auth but live under /v1/tools.

const (
	// defaultWebBaseURL is used when the configured base URL is empty.
	defaultWebBaseURL = "https://api.deepseek.com"
	// maxWebBytes caps one response body.
	maxWebBytes = 4 << 20
	// webHeaderTimeout bounds the wait for response headers.
	webHeaderTimeout = 60 * time.Second
)

// Config wires the tools to an endpoint and to the session's scratch directory.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	// Scratch is the one directory the tools write to: bash runs in it and
	// write refuses any path outside it.
	Scratch string
	// Ask reaches the user; nil withholds the ask tool.
	Ask Asker
	// Changes stages the edits the model proposes; nil makes the session
	// read-only and withholds the editing tools.
	Changes *change.Set
	// Review puts each change to the user as it is staged; nil leaves them for
	// review after the turn.
	Review Reviewer
}

// webClient is the shared client for both web tools.
var webClient = httpx.NewClient(webHeaderTimeout)

// Search finds web pages for a query.
type Search struct{ cfg Config }

// Name implements Tool.
func (Search) Name() string { return "search" }

// Meta implements Tool.
func (Search) Meta(args json.RawMessage) Meta {
	a, _ := decode[searchArgs]("search", args)

	return Meta{Offered: true, Parallel: true, Summary: text.OneLine(a.Query)}
}

// Schema implements Tool.
func (s Search) Schema() openai.Schema {
	return openai.Schema{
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

// searchArgs is both the tool's arguments and the API's request body: they
// carry the same fields, and omitempty only affects encoding.
type searchArgs struct {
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
func (s Search) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[searchArgs]("search", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Query == "" {
		return openai.ToolOutput{}, required("search", "query")
	}

	var resp searchResponse
	if err := s.cfg.post(ctx, "/v1/tools/search", a, &resp); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("search: %w", err)
	}

	return openai.ToolOutput{Text: formatResults(resp.Results)}, nil
}

func formatResults(results []searchResult) string {
	if len(results) == 0 {
		return "[tau: search returned no results]\n"
	}

	blocks := make([]string, 0, len(results))
	for i, r := range results {
		var b strings.Builder
		_, _ = fmt.Fprintf(&b, "%d. %s\n%s\n", i+1, text.OneLine(r.Title), r.URL)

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

// Meta implements Tool.
func (Fetch) Meta(args json.RawMessage) Meta {
	a, _ := decode[fetchArgs]("fetch", args)

	return Meta{Offered: true, Parallel: true, Summary: text.OneLine(a.URL)}
}

// Schema implements Tool.
func (f Fetch) Schema() openai.Schema {
	return openai.Schema{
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
func (f Fetch) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[fetchArgs]("fetch", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.URL == "" {
		return openai.ToolOutput{}, required("fetch", "url")
	}
	if err := checkURL(a.URL); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("fetch: %w", err)
	}

	var resp fetchResponse
	if err := f.cfg.post(ctx, "/v1/tools/fetch", fetchArgs{URL: a.URL}, &resp); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("fetch: %w", err)
	}
	if strings.TrimSpace(resp.Content) == "" {
		return openai.ToolOutput{}, fmt.Errorf("fetch: %s returned no content", a.URL)
	}

	if !strings.HasSuffix(resp.Content, "\n") {
		return openai.ToolOutput{Text: resp.Content + "\n"}, nil
	}

	return openai.ToolOutput{Text: resp.Content}, nil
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

// post sends one JSON request to the web API and decodes the JSON reply.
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
		return &httpx.StatusError{Status: resp.StatusCode, Body: errorMessage(data)}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	return nil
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

	return text.OneLine(string(data))
}
