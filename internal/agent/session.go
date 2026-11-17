package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// SessionVersion is the layout version of a transcript.
const SessionVersion = 3

// transcriptBytes is how much of a tool result a transcript keeps. The live
// context holds the whole result; the file holds its head and tail with a
// marker saying so, so a continued session still reads what a call produced
// without the file growing to the size of everything the tools printed.
const transcriptBytes = 1024

// Session is the transcript on disk: a header line naming the model and the
// working directory, then one message per line, with a {"type":"new"} line
// where /new started over. The file is created with the first record, so a run
// that sends nothing leaves none behind; a new transcript that never got an
// answer is removed when it closes, so a question that failed before the model
// replied leaves none behind either.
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

// record is one transcript line read back: the header, a /new boundary or a
// message.
type record struct {
	header
	Type string `json:"type,omitempty"`
	openai.Message
}

// NewSession returns a transcript that will be written to path.
func NewSession(path, model, cwd string) *Session {
	return &Session{path: path, header: &header{V: SessionVersion, Model: model, Cwd: cwd}}
}

// OpenSession continues the transcript at path and returns the conversation
// since its last /new.
func OpenSession(path string) (*Session, []openai.Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	messages, err := loadMessages(f)
	if err != nil {
		return nil, nil, err
	}
	if err := endLine(path); err != nil {
		return nil, nil, err
	}

	return &Session{path: path}, messages, nil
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
	if err != nil && err != io.EOF {
		return "", err
	}
	h, err := readHeader(line)

	return h.Cwd, err
}

// SessionInfo describes a transcript for the /resume picker.
type SessionInfo struct {
	Path string
	Cwd  string
	// Modified is when a record last reached the transcript.
	Modified time.Time
	// First is the first question of the conversation since the last /new,
	// and Questions counts the messages the user sent in it.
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
	messages, err := loadMessages(bytes.NewReader(data))
	if err != nil {
		return SessionInfo{}, err
	}
	s := SessionInfo{Path: path, Cwd: h.Cwd, Modified: info.ModTime()}
	for _, m := range messages {
		if m.Role != openai.RoleUser {
			continue
		}
		if s.Questions == 0 {
			s.First = m.Text
		}
		s.Questions++
	}

	return s, nil
}

func readHeader(line []byte) (header, error) {
	var h header
	if json.Unmarshal(line, &h) != nil || h.V != SessionVersion {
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

// recordMessage appends one message, clipping its tool results.
func (s *Session) recordMessage(m openai.Message) error {
	m.Results = slices.Clone(m.Results)
	for i := range m.Results {
		m.Results[i].Content = clipResult(m.Results[i].Content)
	}
	if m.Role != openai.RoleUser {
		s.answered = true
	}

	return s.write(m)
}

// recordNew appends the boundary /new leaves behind.
func (s *Session) recordNew() error {
	return s.write(struct {
		Type string `json:"type"`
	}{"new"})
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
		s.created = os.IsNotExist(statErr)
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

// clipResult is the form a transcript keeps of one result.
func clipResult(s string) string {
	if len(s) <= transcriptBytes {
		return s
	}
	cut := text.Bytes(s, transcriptBytes/2, transcriptBytes-transcriptBytes/2)

	return cut.Inline(fmt.Sprintf("[tau: transcript keeps %d of %d bytes]", transcriptBytes, len(s)))
}

// loadMessages reads a transcript back into the conversation since its last
// /new. A line that does not parse, such as one a crash cut short, is skipped.
func loadMessages(r io.Reader) ([]openai.Message, error) {
	var (
		messages []openai.Message
		// open holds the calls still waiting for a result.
		open []string
	)
	br := bufio.NewReader(r)
	for first := true; ; first = false {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		if first {
			if _, herr := readHeader(line); herr != nil {
				return nil, herr
			}
		} else if len(bytes.TrimSpace(line)) > 0 {
			var rec record
			if json.Unmarshal(line, &rec) == nil {
				switch {
				case rec.Type == "new":
					messages, open = nil, nil
				case rec.Role != "":
					if rec.Role != openai.RoleTool {
						messages, open = closeOpen(messages, open), nil
					}
					for _, res := range rec.Results {
						open = slices.DeleteFunc(open, func(id string) bool { return id == res.CallID })
					}
					for _, c := range rec.Calls {
						open = append(open, c.ID)
					}
					messages = append(messages, rec.Message)
				}
			}
		}
		if err == io.EOF {
			return closeOpen(messages, open), nil
		}
	}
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
