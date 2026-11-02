package openai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/core"
)

// testImage is a valid 3x2 PNG payload with matching metadata.
func testImage(t testing.TB) core.ImagePart {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(x * 70), G: uint8(y * 90), B: 7, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())

	return core.ImagePart{
		Source:       "/tmp/shot.png",
		MIME:         "image/png",
		SourceWidth:  3,
		SourceHeight: 2,
		Width:        3,
		Height:       2,
		Bytes:        buf.Len(),
		SHA256:       hex.EncodeToString(sum[:]),
		Data:         buf.Bytes(),
	}
}

// capture sends req and returns the decoded request body the server saw.
func capture(t *testing.T, req core.Request) map[string]any {
	t.Helper()
	bodies := make(chan []byte, 1)
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(r.Body)
		bodies <- body.Bytes()
		writeSSE(t, w, textFrame(t, "ok"))
		writeSSE(t, w, finishFrame(t, "stop"))
		writeSSE(t, w, "[DONE]")
	})

	stream, err := c.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collect(t, stream)

	var body []byte
	select {
	case body = <-bodies:
	default:
		t.Fatal("the server saw no request")
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode body: %v", err)
	}

	return got
}

func messages(t *testing.T, body map[string]any) []any {
	t.Helper()
	raw, ok := body["messages"].([]any)
	if !ok {
		t.Fatalf("messages = %#v", body["messages"])
	}

	return raw
}

// parts decodes array content and fails on the string shape.
func parts(t *testing.T, msg map[string]any) []map[string]any {
	t.Helper()
	raw, ok := msg["content"].([]any)
	if !ok {
		t.Fatalf("content = %#v, want parts", msg["content"])
	}
	out := make([]map[string]any, len(raw))
	for i, p := range raw {
		out[i] = p.(map[string]any)
	}

	return out
}

func TestWireRequestCarriesToolImages(t *testing.T) {
	part := testImage(t)
	body := capture(t, core.Request{
		Model:  "m",
		System: "system",
		Messages: []core.Message{
			{Role: core.RoleUser, Text: "explain /tmp/shot.png"},
			{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"/tmp/shot.png"}`)}}},
			{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "PNG image: 3x2", Images: []core.ImagePart{part}}}},
			{Role: core.RoleUser, Text: "thanks"},
		},
	})

	msgs := messages(t, body)
	if got := msgs[0].(map[string]any)["content"]; got != "system" {
		t.Fatalf("system content = %#v, want the text-only shape", got)
	}

	tool := msgs[3].(map[string]any)
	if tool["role"] != "tool" || tool["tool_call_id"] != "c1" {
		t.Fatalf("tool message = %#v", tool)
	}
	ps := parts(t, tool)
	if len(ps) != 2 || ps[0]["type"] != "text" || ps[0]["text"] != "PNG image: 3x2" {
		t.Fatalf("parts = %#v", ps)
	}
	imagePart := ps[1]
	if imagePart["type"] != "image_url" {
		t.Fatalf("image part = %#v", imagePart)
	}
	url := imagePart["image_url"].(map[string]any)["url"].(string)
	if !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("url = %q", url)
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(payload, part.Data) {
		t.Fatal("the wire payload does not match the snapshot")
	}
	img, err := png.Decode(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 3 || b.Dy() != 2 {
		t.Fatalf("decoded dimensions = %dx%d", b.Dx(), b.Dy())
	}

	// A text-only user turn after the image keeps the plain string shape.
	if got := msgs[4].(map[string]any)["content"]; got != "thanks" {
		t.Fatalf("user content = %#v, want the text-only shape", got)
	}
}

func TestWireRequestCarriesOneImagePerResult(t *testing.T) {
	a, b := testImage(t), testImage(t)
	b.Data = append([]byte{}, a.Data...)
	body := capture(t, core.Request{Messages: []core.Message{
		{Role: core.RoleTool, Results: []core.ResultPart{
			{CallID: "c1", Content: "one", Images: []core.ImagePart{a}},
		}},
		{Role: core.RoleTool, Results: []core.ResultPart{
			{CallID: "c2", Content: "two", Images: []core.ImagePart{b}},
		}},
	}})

	// Every occurrence appears exactly once on the wire.
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(raw), "data:image/png;base64,"); got != 2 {
		t.Fatalf("data URLs = %d, want one per result", got)
	}
	for _, m := range messages(t, body) {
		if ps := parts(t, m.(map[string]any)); len(ps) != 2 || ps[1]["type"] != "image_url" {
			t.Fatalf("message = %#v", m)
		}
	}
}

func TestWireRequestCarriesUserRoleImages(t *testing.T) {
	part := testImage(t)
	body := capture(t, core.Request{Messages: []core.Message{
		{Role: core.RoleUser, Text: "summary input", Images: []core.ImagePart{part}},
	}})

	ps := parts(t, messages(t, body)[0].(map[string]any))
	if len(ps) != 2 || ps[0]["type"] != "text" || ps[1]["type"] != "image_url" {
		t.Fatalf("parts = %#v", ps)
	}
}

func TestWireRequestRejectsImagesInTheWrongPlace(t *testing.T) {
	part := testImage(t)
	for _, tc := range []struct {
		name string
		msg  core.Message
	}{
		{"assistant", core.Message{Role: core.RoleAssistant, Text: "hi", Images: []core.ImagePart{part}}},
		{"system", core.Message{Role: core.RoleSystem, Text: "hi", Images: []core.ImagePart{part}}},
		{"tool envelope", core.Message{Role: core.RoleTool, Images: []core.ImagePart{part}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := newWireRequest(core.Request{Messages: []core.Message{tc.msg}}); err == nil {
				t.Fatal("images were accepted on the wrong role")
			}
		})
	}
}

func TestImageValidationRejectsBadPayloads(t *testing.T) {
	valid := testImage(t)
	cases := map[string]core.ImagePart{
		"no payload":     {MIME: "image/png", Width: 1, Height: 1},
		"wrong size":     {MIME: valid.MIME, Width: 3, Height: 2, Bytes: valid.Bytes + 1, Data: valid.Data},
		"unsupported":    {MIME: "image/gif", Width: 3, Height: 2, Bytes: valid.Bytes, Data: valid.Data},
		"zero dimension": {MIME: valid.MIME, Width: 0, Height: 2, Bytes: valid.Bytes, Data: valid.Data},
	}
	for name, part := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newWireRequest(core.Request{Messages: []core.Message{{Role: core.RoleUser, Images: []core.ImagePart{part}}}}); err == nil {
				t.Fatal("the invalid image was accepted")
			}
		})
	}

	tooMany := make([]core.ImagePart, core.MaxActiveImages+1)
	for i := range tooMany {
		tooMany[i] = valid
	}
	if _, err := newWireRequest(core.Request{Messages: []core.Message{{Role: core.RoleUser, Images: tooMany}}}); err == nil {
		t.Fatal("too many images were accepted")
	}

	oversized := valid
	oversized.Data = make([]byte, core.MaxImageBytes+1)
	oversized.Bytes = len(oversized.Data)
	if _, err := newWireRequest(core.Request{Messages: []core.Message{{Role: core.RoleUser, Images: []core.ImagePart{oversized}}}}); err == nil {
		t.Fatal("an image over the per-image cap was accepted")
	}
}

func TestOversizedRequestFailsBeforeTheNetwork(t *testing.T) {
	var calls int
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		writeSSE(t, w, finishFrame(t, "stop"))
	})

	big := testImage(t)
	big.Data = make([]byte, core.MaxImageBytes)
	big.Bytes = len(big.Data)
	images := []core.ImagePart{big, big, big, big}
	_, err := c.Stream(context.Background(), core.Request{Messages: []core.Message{{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c", Images: images}}}}})
	if !errors.Is(err, core.ErrRequestTooLarge) {
		t.Fatalf("error = %v, want ErrRequestTooLarge", err)
	}
	if calls != 0 {
		t.Fatalf("HTTP calls = %d, want none", calls)
	}
}

func TestExactJSONByteLimit(t *testing.T) {
	saved := requestLimit
	requestLimit = 1500
	t.Cleanup(func() { requestLimit = saved })

	var calls int
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		writeSSE(t, w, finishFrame(t, "stop"))
	})

	// Quoting expands on the wire, so the estimate passes and the exact check
	// must stop it.
	text := strings.Repeat(`"`, 1300)
	_, err := c.Stream(context.Background(), core.Request{Model: "m", Messages: []core.Message{{Role: core.RoleUser, Text: text}}})
	if !errors.Is(err, core.ErrRequestTooLarge) {
		t.Fatalf("error = %v, want ErrRequestTooLarge", err)
	}
	if calls != 0 {
		t.Fatalf("HTTP calls = %d, want none", calls)
	}
}

const sentinel = "data:image/png;base64,SUPERSECRETPAYLOAD"

func TestImageRequestHTTPErrorIsWithheld(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		check  func(t *testing.T, err error)
	}{
		{"echoed payload", 400, `{"error":{"message":"invalid image ` + sentinel + `"}}`, func(t *testing.T, err error) {
			if err == nil || strings.Contains(err.Error(), "SUPERSECRETPAYLOAD") || strings.Contains(err.Error(), "data:image") {
				t.Fatalf("error = %v, want a withheld body", err)
			}
			if !strings.Contains(err.Error(), "image") {
				t.Fatalf("error = %v, want the image category", err)
			}
		}},
		{"context length survives", 400, `{"error":{"message":"This model's maximum context length is ... ` + sentinel + `"}}`, func(t *testing.T, err error) {
			if !errors.Is(err, core.ErrContext) {
				t.Fatalf("error = %v, want ErrContext", err)
			}
			if strings.Contains(err.Error(), "SUPERSECRETPAYLOAD") {
				t.Fatalf("error = %v, want the payload withheld", err)
			}
		}},
		{"too large", 413, "request entity too large", func(t *testing.T, err error) {
			if !errors.Is(err, core.ErrRequestTooLarge) {
				t.Fatalf("error = %v, want ErrRequestTooLarge", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := c.Stream(context.Background(), core.Request{Messages: []core.Message{
				{Role: core.RoleUser, Text: "look", Images: []core.ImagePart{testImage(t)}},
			}})
			tc.check(t, err)
		})
	}
}

func TestTextOnlyErrorBodyIsUnchanged(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"plain rejection"}}`))
	})
	_, err := c.Stream(context.Background(), core.Request{Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err == nil || !strings.Contains(err.Error(), "plain rejection") {
		t.Fatalf("error = %v, want the provider's text", err)
	}
}

func TestImageRequestSSEErrorIsWithheld(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, `{"error":{"message":"bad `+sentinel+`","type":"invalid_request_error"}}`)
		writeSSE(t, w, "[DONE]")
	})
	stream, err := c.Stream(context.Background(), core.Request{Messages: []core.Message{
		{Role: core.RoleUser, Text: "look", Images: []core.ImagePart{testImage(t)}},
	}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _, _, err = collectResult(t, stream)
	if err == nil || strings.Contains(err.Error(), "SUPERSECRETPAYLOAD") {
		t.Fatalf("error = %v, want the payload withheld", err)
	}
}

func TestImageRequestDebugLogHasMetadataOnly(t *testing.T) {
	var buf bytes.Buffer
	part := testImage(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, textFrame(t, "ok"))
		writeSSE(t, w, finishFrame(t, "stop"))
		writeSSE(t, w, "[DONE]")
	}))
	t.Cleanup(srv.Close)
	c := New(Config{APIKey: "test", BaseURL: srv.URL, Log: log.New(&buf, "", 0)})

	stream, err := c.Stream(context.Background(), core.Request{Messages: []core.Message{
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "PNG", Images: []core.ImagePart{part}}}},
	}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collect(t, stream)

	logged := buf.String()
	if strings.Contains(logged, "base64") || strings.Contains(logged, base64.StdEncoding.EncodeToString(part.Data)) {
		t.Fatalf("log carries the payload: %s", logged)
	}
	for _, want := range []string{"image payloads withheld", part.SHA256, part.Source, "3x2"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log = %q, want %q", logged, want)
		}
	}
}

func TestTextOnlyDebugLogIsUnchanged(t *testing.T) {
	var buf bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, textFrame(t, "ok"))
		writeSSE(t, w, finishFrame(t, "stop"))
		writeSSE(t, w, "[DONE]")
	}))
	t.Cleanup(srv.Close)
	c := New(Config{APIKey: "test", BaseURL: srv.URL, Log: log.New(&buf, "", 0)})

	stream, err := c.Stream(context.Background(), core.Request{Messages: []core.Message{{Role: core.RoleUser, Text: "hello"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collect(t, stream)
	if !strings.Contains(buf.String(), `"hello"`) || strings.Contains(buf.String(), "withheld") {
		t.Fatalf("log = %q, want the full body", buf.String())
	}
}

// BenchmarkWireRequestWithImage covers the boundary serialization: validation,
// the data URL and JSON escaping of one full-size image.
func BenchmarkWireRequestWithImage(b *testing.B) {
	part := testImage(b)
	part.Data = make([]byte, core.MaxImageBytes)
	part.Bytes = len(part.Data)
	req := core.Request{Messages: []core.Message{
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "PNG image", Images: []core.ImagePart{part}}}},
	}}
	b.ReportAllocs()
	b.SetBytes(int64(len(part.Data)))
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		wire, err := newWireRequest(req)
		if err != nil {
			b.Fatal(err)
		}
		body, err := json.Marshal(wire)
		if err != nil {
			b.Fatal(err)
		}
		if len(body) == 0 {
			b.Fatal("no body")
		}
	}
}

// Text-only requests keep the exact wire shape they had before images existed:
// plain string content, omitted assistant content, and an empty string for an
// empty tool result.
func TestTextOnlyWireShapeIsUnchanged(t *testing.T) {
	req, err := newWireRequest(core.Request{
		Model:  "m",
		System: "sys",
		Messages: []core.Message{
			{Role: core.RoleUser, Text: "hi"},
			{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c1", Name: "read"}}},
			{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1"}}},
			{Role: core.RoleSystem, Text: "note"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"m","messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","content":"","tool_call_id":"c1"},{"role":"system","content":"note"}],"stream":true,"stream_options":{"include_usage":true}}`
	if string(body) != want {
		t.Fatalf("body = %s\nwant    %s", body, want)
	}
}
