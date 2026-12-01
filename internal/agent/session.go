package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// SessionVersion is the layout version of a transcript this tau writes.
// Version 4 keeps tool results whole and adds the /compact boundary.
const SessionVersion = 4

// oldestSessionVersion is the oldest layout this tau still reads. A version 3
// transcript clipped every tool result as it wrote it.
const oldestSessionVersion = 3

// transcriptBytes is how much of an older tool result a continued session
// keeps: its head and tail, with a marker saying so.
const transcriptBytes = 1024

// resumeBytes is how much tool output a continued session keeps whole: the
// newest results, up to this many bytes together, read as the model saw them,
// and every result before them is cut to transcriptBytes. It is four tool
// results at the output cap, so the files and commands the last turns worked
// with are still there, without a long session filling the context the moment
// it is continued.
const resumeBytes = 256 << 10

// recordBytes bounds one tool result in the file: the tool output cap, plus
// room for the notes tau adds to a result after it. A result is capped before
// it reaches the conversation, so this only guards the file.
const recordBytes = defaultToolBudget + transcriptBytes

// clipMarker opens the marker of a result a transcript shortened.
const clipMarker = "[tau: transcript keeps "

// Session is the transcript on disk: a header line naming the model and the
// working directory, then one message per line, with a {"type":"compact"} line,
// carrying the summary, where /compact replaced the conversation with it. One
// transcript holds one conversation: /new starts another file, so a
// {"type":"new"} line only appears in transcripts an earlier tau wrote, and is
// still read as the boundary it was. The file is created with the first record,
// so a run that sends nothing leaves none behind; a new transcript that never
// got an answer is removed when it closes, so a question that failed before the
// model replied leaves none behind either.
type Session struct {
	path string
	// header is written before the first record of a new transcript.
	header *header
	f      *os.File
	// created reports that this session opened the file itself.
	created bool
	// answered reports that a record beyond the question reached the file.
	answered bool
}

type header struct {
	V     int    `json:"v"`
	Model string `json:"model,omitempty"`
	Cwd   string `json:"cwd"`
}

// record is one transcript line read back: the header, a message, or a
// boundary: a /compact one carries the summary as its Text, the steer the user
// gave it as Focus and what it cost as Usage, and a /new one is bare, which
// only transcripts of an earlier tau hold.
type record struct {
	header
	Type  string `json:"type,omitempty"`
	Focus string `json:"focus,omitempty"`
	openai.Message
}

// compactRecord is the /compact boundary as it is written.
type compactRecord struct {
	Type  string        `json:"type"`
	Focus string        `json:"focus,omitempty"`
	Text  string        `json:"text"`
	Usage *openai.Usage `json:"usage,omitempty"`
}

// NewSession returns a transcript that will be written to path.
func NewSession(path, model, cwd string) *Session {
	return &Session{path: path, header: &header{V: SessionVersion, Model: model, Cwd: cwd}}
}

// OpenSession continues the transcript at path and returns the conversation
// since its last /new or /compact, with the tool results before the newest
// resumeBytes of them cut to their head and tail and marked Clipped.
func OpenSession(path string) (*Session, []openai.Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	conv, err := loadConversation(f)
	if err != nil {
		return nil, nil, err
	}
	if err := endLine(path); err != nil {
		return nil, nil, err
	}
	clipOlder(conv.messages, resumeBytes)

	return &Session{path: path}, conv.messages, nil
}

// endLine ends a transcript that a crash cut off mid-record with a newline,
// so the next record is appended on a line of its own instead of joining the
// torn one, which loading skips.
func endLine(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, info.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	_, err = f.Write([]byte{'\n'})

	return err
}

// SessionCwd reads the working directory a transcript was recorded in, failing
// for one this tau cannot continue.
func SessionCwd(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	h, err := readHeader(line)

	return h.Cwd, err
}

// SessionInfo describes a transcript for the /resume picker. A transcript holds
// one conversation, so the first question and the count cover what the picker
// offers.
type SessionInfo struct {
	Path string
	Cwd  string
	// Modified is when a record last reached the transcript.
	Modified time.Time
	// First is the conversation's first question, and Questions counts the
	// messages the user sent.
	First     string
	Questions int
}

// ID is the transcript's file stem, as Session.ID names it.
func (i SessionInfo) ID() string {
	return strings.TrimSuffix(filepath.Base(i.Path), ".jsonl")
}

// ReadSessionInfo summarizes the transcript at path, failing for one this tau
// cannot continue.
func ReadSessionInfo(path string) (SessionInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SessionInfo{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return SessionInfo{}, err
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	h, err := readHeader(line)
	if err != nil {
		return SessionInfo{}, err
	}
	conv, err := loadConversation(bytes.NewReader(data))
	if err != nil {
		return SessionInfo{}, err
	}

	return SessionInfo{Path: path, Cwd: h.Cwd, Modified: info.ModTime(), First: conv.first, Questions: conv.questions}, nil
}

func readHeader(line []byte) (header, error) {
	var h header
	if json.Unmarshal(line, &h) != nil || h.V < oldestSessionVersion || h.V > SessionVersion {
		return h, errors.New("the transcript was written by another version of tau and cannot be continued")
	}

	return h, nil
}

// ID is the transcript's file stem, which also names its scratch directory.
func (s *Session) ID() string {
	return strings.TrimSuffix(filepath.Base(s.path), ".jsonl")
}

// Close closes the transcript file, if a record opened it, and removes a new
// transcript that holds no answer.
func (s *Session) Close() error {
	if s == nil || s.f == nil {
		return nil
	}
	err := s.f.Close()
	if s.created && !s.answered {
		if rerr := os.Remove(s.path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && err == nil {
			err = rerr
		}
	}

	return err
}

// recordMessage appends one message. Its tool results are kept whole, up to
// recordBytes each: loading decides how much of them a continued session
// reads.
func (s *Session) recordMessage(m openai.Message) error {
	m.Results = slices.Clone(m.Results)
	for i := range m.Results {
		m.Results[i].Content, _ = clipResult(m.Results[i].Content, recordBytes)
	}
	if m.Role != openai.RoleUser {
		s.answered = true
	}

	return s.write(m)
}

// recordCompact appends the boundary /compact leaves behind: the summary the
// conversation continues from, the focus it was asked for and what it cost.
func (s *Session) recordCompact(focus, summary string, usage *openai.Usage) error {
	return s.write(compactRecord{Type: "compact", Focus: focus, Text: summary, Usage: usage})
}

// write appends one record, creating the file and writing its header first.
func (s *Session) write(v any) error {
	if s.f == nil {
		if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
			return err
		}
		// A file this session did not make belongs to an earlier run and is
		// never removed, even when this run adds only a question.
		_, statErr := os.Stat(s.path)
		f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		s.f = f
		s.created = errors.Is(statErr, fs.ErrNotExist)
	}
	enc := json.NewEncoder(s.f)
	if s.header != nil {
		if err := enc.Encode(s.header); err != nil {
			return err
		}
		s.header = nil
	}

	return enc.Encode(v)
}

// clipResult cuts s to its head and tail within limit bytes, with a marker
// saying so, and reports whether it cut anything.
func clipResult(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	cut := text.Bytes(s, limit/2, limit-limit/2)

	return cut.Inline(fmt.Sprintf("%s%d of %d bytes]", clipMarker, limit, len(s))), true
}

// clipOlder keeps the newest tool results whole while together they fit in
// budget bytes, and cuts the first one that does not, and every one before it,
// to transcriptBytes, marking each one it cut as Clipped. A result a version 3
// transcript already clipped is left as it is. The results are changed in
// place.
func clipOlder(messages []openai.Message, budget int) {
	kept, over := 0, false
	for i := len(messages) - 1; i >= 0; i-- {
		results := messages[i].Results
		for j := len(results) - 1; j >= 0; j-- {
			r := &results[j]
			if !over && kept+len(r.Content) <= budget {
				kept += len(r.Content)
				continue
			}
			over = true
			if r.Clipped {
				continue
			}
			if content, cut := clipResult(r.Content, transcriptBytes); cut {
				r.Content, r.Clipped = content, true
			}
		}
	}
}

// conversation is a transcript read back: the messages it holds since its last
// boundary, and the questions the user asked since the last /new, which a
// /compact does not end.
type conversation struct {
	messages []openai.Message
	// first is the first question since the last /new, and questions counts
	// them.
	first     string
	questions int
}

// loadConversation reads a transcript back into the conversation since its
// last /new or /compact. A line that does not parse, such as one a crash cut
// short, is skipped. A version 3 transcript clipped its results as it wrote
// them, so a result there that carries the marker is marked Clipped.
func loadConversation(r io.Reader) (conversation, error) {
	var (
		conv conversation
		// open holds the calls still waiting for a result.
		open    []string
		version int
	)
	br := bufio.NewReader(r)
	for first := true; ; first = false {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return conversation{}, err
		}
		if first {
			h, herr := readHeader(line)
			if herr != nil {
				return conversation{}, herr
			}
			version = h.V
		} else if len(bytes.TrimSpace(line)) > 0 {
			var rec record
			if json.Unmarshal(line, &rec) == nil {
				open = conv.add(rec, open, version)
			}
		}
		if errors.Is(err, io.EOF) {
			conv.messages = closeOpen(conv.messages, open)

			return conv, nil
		}
	}
}

// add applies one record of a transcript in the given layout version to the
// conversation, and returns the calls still open after it.
func (c *conversation) add(rec record, open []string, version int) []string {
	switch {
	case rec.Type == "new":
		// A boundary an earlier tau wrote: /new starts a transcript of its
		// own now, and this tau only reads the line.
		*c = conversation{}

		return nil
	case rec.Type == "compact":
		c.messages = compactedHistory(rec.Text)

		return nil
	case rec.Role == "":
		return open
	}
	if rec.Role != openai.RoleTool {
		c.messages, open = closeOpen(c.messages, open), nil
	}
	if rec.Role == openai.RoleUser {
		if c.questions == 0 {
			c.first = rec.Text
		}
		c.questions++
	}
	for i, res := range rec.Results {
		open = slices.DeleteFunc(open, func(id string) bool { return id == res.CallID })
		if version < 4 && strings.Contains(res.Content, clipMarker) {
			rec.Results[i].Clipped = true
		}
	}
	for _, call := range rec.Calls {
		open = append(open, call.ID)
	}

	c.messages = append(c.messages, rec.Message)

	return open
}

// closeOpen answers the calls a process that died mid-call left without a
// result, so the next request carries an answer for every call.
func closeOpen(messages []openai.Message, open []string) []openai.Message {
	for _, id := range open {
		messages = append(messages, openai.Message{Role: openai.RoleTool, Results: []openai.ResultPart{{
			CallID:      id,
			Content:     "interrupted: the transcript ended before this call returned",
			IsError:     true,
			Interrupted: true,
		}}})
	}

	return messages
}

// hasClipped reports whether messages hold a tool result a transcript
// shortened.
func hasClipped(messages []openai.Message) bool {
	for _, m := range messages {
		for _, r := range m.Results {
			if r.Clipped {
				return true
			}
		}
	}

	return false
}
