package streamdecoder

import (
	"bytes"
	"errors"
	"sync"
)

type Event struct {
	Type string
	Data []byte
	Raw  []byte
}

type Format string

const (
	FormatSSE    Format = "sse"
	FormatNDJSON Format = "ndjson"
)

type Decoder interface {
	Format() Format
	Write(p []byte) ([]*Event, error)
}

func NewSSE() *SSEDecoder {
	return &SSEDecoder{}
}

func NewNDJSON() Decoder {
	return &ndjsonStreamDecoder{}
}

// SSEDecoder buffers incomplete events between writes.
type SSEDecoder struct {
	buf bytes.Buffer
}

func (d *SSEDecoder) Format() Format {
	return FormatSSE
}

// HasPendingEvent reports whether EOF would discard an unterminated SSE event.
func (d *SSEDecoder) HasPendingEvent() bool {
	return len(bytes.TrimSpace(d.buf.Bytes())) > 0
}

func normalizeSSEBytes(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

func (d *SSEDecoder) Write(p []byte) ([]*Event, error) {
	d.buf.Write(p)

	data := normalizeSSEBytes(d.buf.Bytes())
	if len(data) == 0 {
		return nil, nil
	}

	var events []*Event
	// Process all complete SSE events and keep a partial trailing event buffered.
	for {
		idx := bytes.Index(data, []byte("\n\n"))
		if idx < 0 {
			break
		}
		event := d.parseEvent(data[:idx+2])
		events = append(events, event)
		data = data[idx+2:]
	}

	// Retain incomplete data so the next Write call can finish the event.
	d.buf.Reset()
	if len(data) > 0 {
		d.buf.Write(data)
	}

	if len(events) == 0 {
		return nil, nil
	}
	return events, nil
}

var sseScratch = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// Visit calls visit with each complete event. Event slices borrow the current
// input or scratch storage and remain valid only for the callback. Returning
// false discards the rest of the batch.
func (d *SSEDecoder) Visit(p []byte, visit func(Event) bool) {
	if d.buf.Len() != 0 {
		d.buf.Write(p)
		p = d.buf.Bytes()
	}
	if bytes.Contains(p, []byte("\r\n")) {
		scratch := sseScratch.Get().(*bytes.Buffer)
		defer func() {
			if scratch.Cap() <= 64*1024 {
				scratch.Reset()
				sseScratch.Put(scratch)
			}
		}()
		for len(p) > 0 {
			idx := bytes.Index(p, []byte("\r\n"))
			if idx < 0 {
				scratch.Write(p)
				break
			}
			scratch.Write(p[:idx])
			scratch.WriteByte('\n')
			p = p[idx+2:]
		}
		p = scratch.Bytes()
	}
	for {
		idx := bytes.Index(p, []byte("\n\n"))
		if idx < 0 {
			break
		}
		if !visit(parseSSEEvent(p[:idx+2])) {
			d.buf.Reset()
			return
		}
		p = p[idx+2:]
	}
	d.buf.Reset()
	d.buf.Write(p)
}

func (d *SSEDecoder) parseEvent(data []byte) *Event {
	event := parseSSEEvent(data)
	return &event
}

func parseSSEEvent(data []byte) Event {
	event := Event{Raw: data}
	data = data[:len(data)-2]
	var dataLines [][]byte
	sawData := false
	for len(data) > 0 {
		line, remainder, _ := bytes.Cut(data, []byte("\n"))
		data = remainder
		if bytes.HasPrefix(line, []byte("event:")) {
			event.Type = string(bytes.TrimSpace(line[6:]))
		} else if bytes.HasPrefix(line, []byte("data:")) {
			field := bytes.TrimSpace(line[5:])
			if !sawData {
				event.Data = field
				sawData = true
			} else {
				if dataLines == nil {
					dataLines = append(dataLines, event.Data)
				}
				dataLines = append(dataLines, field)
			}
		}
	}
	if dataLines != nil {
		event.Data = bytes.Join(dataLines, []byte("\n"))
	}
	return event
}

type ndjsonStreamDecoder struct {
	buf bytes.Buffer
}

func (d *ndjsonStreamDecoder) Format() Format {
	return FormatNDJSON
}

const maxNDJSONLineSize = 16 << 20 // 16 MiB

var ErrNDJSONLineTooLarge = errors.New("ndjson line too large")

func (d *ndjsonStreamDecoder) Write(p []byte) ([]*Event, error) {
	if _, err := d.buf.Write(p); err != nil {
		return nil, err
	}
	b := d.buf.Bytes()
	events := make([]*Event, 0)
	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] != '\n' {
			continue
		}
		line := b[start:i]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if len(line) > maxNDJSONLineSize {
			return nil, ErrNDJSONLineTooLarge
		}
		if len(line) > 0 {
			raw := bytes.Clone(b[start : i+1])
			data := bytes.Clone(line)
			events = append(events, &Event{
				Data: data,
				Raw:  raw,
			})
		}
		start = i + 1
	}
	if len(b[start:]) > maxNDJSONLineSize {
		return nil, ErrNDJSONLineTooLarge
	}
	if start > 0 {
		remaining := bytes.Clone(b[start:])
		d.buf.Reset()
		if len(remaining) > 0 {
			_, _ = d.buf.Write(remaining)
		}
	}
	return events, nil
}
