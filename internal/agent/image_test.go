package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// imageOf builds a metadata-consistent image part with size encoded bytes.
func imageOf(path string, size int) core.ImagePart {
	data := bytes.Repeat([]byte("TOPSECRETPAYLOAD"), size/16+1)[:size]
	sum := sha256.Sum256(data)

	return core.ImagePart{
		Source:       path,
		MIME:         "image/png",
		SourceWidth:  4,
		SourceHeight: 4,
		Width:        4,
		Height:       4,
		Bytes:        len(data),
		SHA256:       hex.EncodeToString(sum[:]),
		Data:         data,
	}
}

func imageTool(path string, size int) *fakeTool {
	return &fakeTool{name: "read", run: func(context.Context, json.RawMessage) (core.ToolOutput, error) {
		return core.ToolOutput{Text: "PNG image: 4x4; source: " + path, Images: []core.ImagePart{imageOf(path, size)}}, nil
	}}
}

// callOnce is a provider step that asks for one tool call.
func callStep(id, name string) fakeStep {
	return fakeStep{chunks: []core.Chunk{{Call: call(id, name, `{}`)}}}
}

func TestToolImagesAreAppendedWithoutANotice(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		callStep("c1", "read"),
		{chunks: []core.Chunk{{Text: "done"}}},
	}}
	a, events := newTestAgent(t, p, []tool.Tool{imageTool("/tmp/shot.png", 64)}, 5)

	if err := a.Run(context.Background(), "explain this"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkInvariants(t, a.messages)
	part := lastResult(a.messages)
	if part.IsError {
		t.Fatalf("result = %+v, want success", part)
	}
	if len(part.Images) != 1 || !bytes.Equal(part.Images[0].Data, imageOf("x", 64).Data) {
		t.Fatalf("result images = %d, want the snapshot", len(part.Images))
	}

	for _, e := range *events {
		if e.Kind == EventNotice {
			t.Fatalf("notice %q on an attached image; the call line is the only report", e.Notice.Text)
		}
	}
}

func TestImageAdmissionFailsBeforeSuccessEvents(t *testing.T) {
	cases := []struct {
		name  string
		tool  *fakeTool
		want  string
		bytes int
	}{
		{
			name: "count cap",
			tool: &fakeTool{name: "read", run: func(context.Context, json.RawMessage) (core.ToolOutput, error) {
				images := make([]core.ImagePart, core.MaxActiveImages+1)
				for i := range images {
					images[i] = imageOf("/tmp/x.png", 64)
				}

				return core.ToolOutput{Text: "PNG image: 4x4", Images: images}, nil
			}},
			want: "limit is 16",
		},
		{
			name:  "byte cap",
			tool:  imageTool("/tmp/big.png", 6<<20),
			want:  "limit is",
			bytes: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.bytes > 0 {
				imgs := make([]core.ImagePart, tc.bytes)
				for i := range imgs {
					imgs[i] = imageOf("/tmp/big.png", 6<<20)
				}
				tc.tool = &fakeTool{name: "read", run: func(context.Context, json.RawMessage) (core.ToolOutput, error) {
					return core.ToolOutput{Text: "PNG image: 2048x2048", Images: imgs}, nil
				}}
			}
			p := &fakeProvider{steps: []fakeStep{
				callStep("c1", "read"),
				{chunks: []core.Chunk{{Text: "done"}}},
			}}
			a, events := newTestAgent(t, p, []tool.Tool{tc.tool}, 5)

			if err := a.Run(context.Background(), "explain"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			checkInvariants(t, a.messages)
			result := lastResult(a.messages)
			if !result.IsError || len(result.Images) != 0 {
				t.Fatalf("result = %+v, want a failure without images", result)
			}
			if !strings.Contains(result.Content, "image not attached") {
				t.Fatalf("content = %q", result.Content)
			}
			for _, e := range *events {
				if e.Kind == EventNotice {
					t.Fatalf("notice %q on a rejected image", e.Notice.Text)
				}
				if e.Kind == EventCall && !e.Call.Started && !e.Call.IsError {
					t.Fatal("call end reported success after a failed admission")
				}
			}
		})
	}
}

// admittedHistory is a transcript with an old image and a current batch, long
// enough for a compaction to cut at its middle user turn.
func admittedHistory(image core.ImagePart) []core.Message {
	return []core.Message{
		{Role: core.RoleUser, Text: "old"},
		{Role: core.RoleAssistant, Text: "ok"},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "PNG image: 4x4", Images: []core.ImagePart{image}}}},
		{Role: core.RoleUser, Text: "middle"},
		{Role: core.RoleAssistant, Text: "ok"},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c2", Content: "text"}}},
		{Role: core.RoleUser, Text: "current"},
		{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c3", Name: "read"}}},
	}
}

func TestAdmissionCompactsOlderHistoryOnce(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []core.Chunk{{Text: "they looked at an old picture"}}}}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	old := imageOf("/tmp/old.png", 9<<20)
	a.messages = admittedHistory(old)

	out, isErr := a.admit(context.Background(), core.ToolOutput{Text: "PNG image: 4x4", Images: []core.ImagePart{imageOf("/tmp/new.png", 8<<20)}}, false)
	if isErr || len(out.Images) != 1 {
		t.Fatalf("admit = %+v, %v; want the candidate accepted", len(out.Images), isErr)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("provider requests = %d, want one summary", len(p.reqs))
	}
	summary := p.reqs[0]
	if len(summary.Messages) != 1 || len(summary.Messages[0].Images) != 1 {
		t.Fatalf("summary request = %+v, want the old image attached", summary.Messages)
	}
	if !bytes.Equal(summary.Messages[0].Images[0].Data, old.Data) {
		t.Fatal("summary received a different payload")
	}
	for _, want := range []string{`"c1"`, `"/tmp/old.png"`, old.SHA256, "image/png 4x4 -> 4x4"} {
		if !strings.Contains(summary.Messages[0].Text, want) {
			t.Fatalf("summary text = %q, want %q", summary.Messages[0].Text, want)
		}
	}
	if summary.ReasoningEffort != "low" {
		t.Fatalf("summary effort = %q", summary.ReasoningEffort)
	}
	if len(a.messages) != 3 || a.messages[0].Role != core.RoleSystem || !strings.Contains(a.messages[0].Text, "Summary of the 6 messages") {
		t.Fatalf("history = %+v, want the summary plus the current turn", a.messages)
	}
	if n, _ := a.activeImages(); n != 0 {
		t.Fatalf("active images = %d after compaction, want none before the candidate", n)
	}
}

func TestAdmissionRejectionKeepsHistoryIntact(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("summarizer down")}}}
	a, events := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	old := imageOf("/tmp/old.png", 9<<20)
	a.messages = admittedHistory(old)
	before := len(a.messages)

	out, isErr := a.admit(context.Background(), core.ToolOutput{Text: "PNG image: 4x4", Images: []core.ImagePart{imageOf("/tmp/new.png", 8<<20)}}, false)
	if !isErr || len(out.Images) != 0 {
		t.Fatalf("admit = %+v, %v; want rejection", len(out.Images), isErr)
	}
	if !strings.Contains(out.Text, "image not attached") || !strings.Contains(out.Text, "start a new session") {
		t.Fatalf("text = %q", out.Text)
	}
	if len(a.messages) != before {
		t.Fatalf("history length = %d, want %d", len(a.messages), before)
	}
	if len(a.messages[2].Results[0].Images) != 1 || !bytes.Equal(a.messages[2].Results[0].Images[0].Data, old.Data) {
		t.Fatal("the old image was dropped by a failed compaction")
	}
	for _, e := range *events {
		if e.Kind == EventNotice {
			t.Fatal("notice on a rejected image")
		}
	}
}

func TestSessionRecordsImageMetadataOnly(t *testing.T) {
	var log bytes.Buffer
	p := &fakeProvider{steps: []fakeStep{
		callStep("c1", "read"),
		{chunks: []core.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{imageTool("/tmp/shot.png", 64)}, 5)
	attachSession(a, NewSession(&log, Info{Session: "s"}))

	if err := a.Run(context.Background(), "explain"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	part := imageOf("/tmp/shot.png", 64)
	written := log.String()
	if strings.Contains(written, "TOPSECRET") || strings.Contains(written, base64.StdEncoding.EncodeToString(part.Data)) {
		t.Fatalf("session carries the payload: %s", written)
	}
	if !strings.Contains(written, `"image/png"`) || !strings.Contains(written, part.SHA256) || !strings.Contains(written, "/tmp/shot.png") {
		t.Fatalf("session lacks the metadata: %s", written)
	}

	for _, line := range strings.Split(strings.TrimSpace(written), "\n") {
		var record struct {
			Results []struct {
				Images []map[string]any `json:"images"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("record: %v", err)
		}
		for _, r := range record.Results {
			for _, img := range r.Images {
				if _, ok := img["data"]; ok {
					t.Fatalf("session image has a payload field: %v", img)
				}
				for _, key := range []string{"source", "mime", "width", "height", "bytes", "sha256"} {
					if _, ok := img[key]; !ok {
						t.Fatalf("session image lacks %q: %v", key, img)
					}
				}
			}
		}
	}
}

func TestCompactionSummarizesImagesAndKeepsRecentOnes(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []core.Chunk{{Text: "summary"}}}}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 3})

	old := imageOf("/tmp/old.png", 128)
	recent := imageOf("/tmp/recent.png", 256)
	a.messages = []core.Message{
		{Role: core.RoleUser, Text: "start"},
		{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c1", Name: "read"}}},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "PNG image: 4x4", Images: []core.ImagePart{old}}}},
		{Role: core.RoleUser, Text: "middle"},
		{Role: core.RoleAssistant, Text: "ok"},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c2", Content: "text"}}},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c3", Content: "PNG image: 4x4", Images: []core.ImagePart{recent}}}},
		{Role: core.RoleUser, Text: "now"},
		{Role: core.RoleAssistant, Calls: []core.CallPart{{ID: "c4", Name: "read"}}},
	}

	if _, err := a.compact(context.Background()); err != nil {
		t.Fatalf("compact: %v", err)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want one summary", len(p.reqs))
	}
	images := p.reqs[0].Messages[0].Images
	if len(images) != 1 || !bytes.Equal(images[0].Data, old.Data) {
		t.Fatalf("summary images = %d, want only the compacted one", len(images))
	}
	if !strings.Contains(p.reqs[0].Messages[0].Text, `/tmp/old.png`) {
		t.Fatalf("summary text = %q", p.reqs[0].Messages[0].Text)
	}

	n, _ := a.activeImages()
	if n != 1 {
		t.Fatalf("active images = %d, want the retained one", n)
	}
	if len(a.messages) < 2 {
		t.Fatalf("history = %+v", a.messages)
	}
	kept := false
	for _, m := range a.messages {
		for _, r := range m.Results {
			for _, p := range r.Images {
				kept = kept || bytes.Equal(p.Data, recent.Data)
			}
		}
	}
	if !kept {
		t.Fatal("the recent image did not survive the compaction")
	}
}

func TestCompactionFailureLeavesImagesAlone(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("boom")}}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 1})
	old := imageOf("/tmp/old.png", 128)
	a.messages = admittedHistory(old)

	if _, err := a.compact(context.Background()); err == nil {
		t.Fatal("compact succeeded, want the summarizer error")
	}
	if n, _ := a.activeImages(); n != 1 {
		t.Fatalf("active images = %d, want the original one", n)
	}
	if len(a.messages) != 8 {
		t.Fatalf("history length = %d, want it untouched", len(a.messages))
	}
}

func TestRequestTooLargeGetsOneCompaction(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: fmt.Errorf("provider: %w", core.ErrRequestTooLarge)},
		{chunks: []core.Chunk{{Text: "summary"}}},
		{chunks: []core.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()

	if err := a.Run(context.Background(), "continue"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want the failed step, the summary and the retry", len(p.reqs))
	}
	if p.reqs[1].ReasoningEffort != "low" || len(p.reqs[1].Messages) != 1 {
		t.Fatalf("summary request = %+v", p.reqs[1])
	}
	if p.reqs[2].Messages[0].Role != core.RoleSystem || !strings.Contains(p.reqs[2].Messages[0].Text, "Summary of") {
		t.Fatalf("retry messages = %+v, want the summary at the head", p.reqs[2].Messages)
	}
}

func TestRequestTooLargeRetryIsBounded(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: fmt.Errorf("provider: %w", core.ErrRequestTooLarge)},
		{chunks: []core.Chunk{{Text: "summary"}}},
		{streamErr: fmt.Errorf("provider: %w", core.ErrRequestTooLarge)},
		{chunks: []core.Chunk{{Text: "never"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = history()

	err := a.Run(context.Background(), "continue")
	if !errors.Is(err, core.ErrRequestTooLarge) {
		t.Fatalf("error = %v, want ErrRequestTooLarge", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want no unbounded recovery", len(p.reqs))
	}
}

// A read owns its snapshot: deleting the source afterwards affects no later
// request, and no component reopens the path.
func TestImageSnapshotSurvivesSourceDeletion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	var buf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 8, 4))
	for i := range img.Pix {
		img.Pix[i] = 0x40
	}
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{}, buf.Bytes()...)

	p := &fakeProvider{steps: []fakeStep{
		{chunks: []core.Chunk{{Call: &core.CallPart{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"` + path + `"}`)}}}},
		{chunks: []core.Chunk{{Text: "first"}}},
		{chunks: []core.Chunk{{Text: "second"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{tool.Read{}}, 5)

	if err := a.Run(context.Background(), "read it"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(context.Background(), "what did it show?"); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if len(p.reqs) != 3 {
		t.Fatalf("requests = %d, want three", len(p.reqs))
	}
	images := p.reqs[2].Messages[2].Results[0].Images
	if len(images) != 1 || !bytes.Equal(images[0].Data, want) {
		t.Fatalf("replayed images = %d, want the original snapshot", len(images))
	}
}
