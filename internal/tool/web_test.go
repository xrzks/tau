package tool

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// webServer returns a test server that records the last request and answers
// with status and body.
func webServer(t *testing.T, status int, body string) (*httptest.Server, *http.Request, *string) {
	t.Helper()

	var got http.Request
	var payload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		got = *r
		payload = string(data)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	return srv, &got, &payload
}

func TestSearchRequestAndFormat(t *testing.T) {
	body := `{"results":[
		{"rerank_score":2.4,"title":"DeepSeek V4","url":"https://example.com/a",
		 "summary":"V4 is out.","site_name":"Example News","date":"2026-06-01T00:00:00+00:00"},
		{"rerank_score":1,"title":"Other","url":"https://example.com/b","summary":"Second."}
	]}`
	srv, got, payload := webServer(t, http.StatusOK, body)

	res, err := Search{Config{APIKey: "k", BaseURL: srv.URL}}.Run(context.Background(),
		json.RawMessage(`{"query":"DeepSeek site:example.com","count":5}`))
	out := res.Text
	if err != nil {
		t.Fatalf("search: %v", err)
	}

	if got.URL.Path != "/v1/tools/search" {
		t.Fatalf("path = %q", got.URL.Path)
	}
	if h := got.Header.Get("Authorization"); h != "Bearer k" {
		t.Fatalf("authorization = %q", h)
	}
	if *payload != `{"query":"DeepSeek site:example.com","count":5}` {
		t.Fatalf("body = %s", *payload)
	}

	want := "1. DeepSeek V4\nhttps://example.com/a\nscore 2.4 · Example News · 2026-06-01T00:00:00+00:00\n" +
		"V4 is out.\n\n" +
		"2. Other\nhttps://example.com/b\nscore 1\nSecond.\n"
	if out != want {
		t.Fatalf("search = %q, want %q", out, want)
	}
}

func TestSearchNoResults(t *testing.T) {
	srv, _, _ := webServer(t, http.StatusOK, `{"results":[]}`)

	res, err := Search{Config{APIKey: "k", BaseURL: srv.URL}}.Run(context.Background(), json.RawMessage(`{"query":"x"}`))
	out := res.Text
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if want := "[tau: search returned no results]\n"; out != want {
		t.Fatalf("search = %q, want %q", out, want)
	}
}

func TestSearchErrorBody(t *testing.T) {
	srv, _, _ := webServer(t, http.StatusBadRequest,
		`{"error":{"message":"'count' must be between 1 and 50","type":"invalid_request_error","param":null}}`)

	_, err := Search{Config{APIKey: "k", BaseURL: srv.URL}}.Run(context.Background(),
		json.RawMessage(`{"query":"x","count":99}`))
	if err == nil || err.Error() != "failed to search: 400: 'count' must be between 1 and 50" {
		t.Fatalf("err = %v", err)
	}
}

func TestSearchRequiresQuery(t *testing.T) {
	_, err := Search{}.Run(context.Background(), json.RawMessage(`{}`))
	if err == nil || err.Error() != "search: query is required" {
		t.Fatalf("err = %v", err)
	}
}

func TestFetchReturnsMarkdown(t *testing.T) {
	srv, got, payload := webServer(t, http.StatusOK, `{"title":"Example","content":"# Example\n\nBody."}`)

	res, err := Fetch{Config{APIKey: "k", BaseURL: srv.URL}}.Run(context.Background(),
		json.RawMessage(`{"url":"https://example.com/article"}`))
	out := res.Text
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got.URL.Path != "/v1/tools/fetch" {
		t.Fatalf("path = %q", got.URL.Path)
	}
	if *payload != `{"url":"https://example.com/article"}` {
		t.Fatalf("body = %s", *payload)
	}
	if want := "# Example\n\nBody.\n"; out != want {
		t.Fatalf("fetch = %q, want %q", out, want)
	}
}

func TestFetchRejectsBadURL(t *testing.T) {
	cases := map[string]string{
		`{}`:                                 "fetch: url is required",
		`{"url":"file:///etc/passwd"}`:       "failed to fetch: url must use http or https",
		`{"url":"/relative"}`:                "failed to fetch: url must use http or https",
		`{"url":"https://u:p@example.com/"}`: "failed to fetch: url must not contain a username or password",
	}
	for args, want := range cases {
		_, err := Fetch{Config{APIKey: "k"}}.Run(context.Background(), json.RawMessage(args))
		if err == nil || err.Error() != want {
			t.Fatalf("%s: err = %v, want %q", args, err, want)
		}
	}
}

func TestWebNeedsAPIKey(t *testing.T) {
	_, err := Search{}.Run(context.Background(), json.RawMessage(`{"query":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultIncludesWebTools(t *testing.T) {
	names := strings.Join(func() []string {
		var out []string
		for _, s := range Default(Config{Scratch: t.TempDir()}).Schemas() {
			out = append(out, s.Name)
		}

		return out
	}(), ",")
	if want := "read,write,bash," + searchTools(",") + "search,fetch"; names != want {
		t.Fatalf("tools = %s, want %s", names, want)
	}
}
