package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"time"
)

type textHandler struct {
	level       slog.Level
	timeFormat  string
	addSource   bool
	writer      io.Writer
	mu          *sync.Mutex
	attrs       []textAttr
	groupPrefix string
}

type textAttr struct {
	prefix string
	attr   slog.Attr
}

func newTextHandler(w io.Writer, level Level, timeFormat string, addSource bool) slog.Handler {
	return &textHandler{
		level:      level.SlogLevel(),
		timeFormat: timeFormat,
		addSource:  addSource,
		writer:     w,
		mu:         &sync.Mutex{},
	}
}

func (h *textHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *textHandler) Handle(_ context.Context, r slog.Record) error {
	ts := r.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	line := make([]byte, 0, 64+len(r.Message)+16*(len(h.attrs)+r.NumAttrs()))
	line = ts.Local().AppendFormat(line, h.timeFormat)
	line = append(line, " ["...)
	line = append(line, r.Level.String()...)
	line = append(line, "] "...)
	line = appendMessage(line, r.Message)

	if h.addSource {
		if source := r.Source(); source != nil {
			line = h.appendAttr(line, "", slog.String(slog.SourceKey, source.File+":"+strconv.Itoa(source.Line)))
		}
	}

	for _, a := range h.attrs {
		line = h.appendAttr(line, a.prefix, a.attr)
	}
	r.Attrs(func(a slog.Attr) bool {
		line = h.appendAttr(line, h.groupPrefix, a)
		return true
	})
	line = append(line, '\n')

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.writer.Write(line)
	return err
}

func (h *textHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	next.attrs = make([]textAttr, len(h.attrs), len(h.attrs)+len(attrs))
	copy(next.attrs, h.attrs)
	for _, a := range attrs {
		next.attrs = append(next.attrs, textAttr{prefix: h.groupPrefix, attr: a})
	}
	return &next
}

func (h *textHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.groupPrefix += name + "."
	return &next
}

func (h *textHandler) appendAttr(line []byte, prefix string, a slog.Attr) []byte {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return line
	}
	if a.Value.Kind() == slog.KindGroup {
		groupPrefix := prefix
		if a.Key != "" {
			groupPrefix = groupPrefix + a.Key + "."
		}
		for _, child := range a.Value.Group() {
			line = h.appendAttr(line, groupPrefix, child)
		}
		return line
	}
	if a.Key == "" {
		return line
	}
	line = append(line, ' ')
	line = appendField(line, prefix+a.Key)
	line = append(line, '=')
	return appendValue(line, a.Value, h.timeFormat)
}

func appendValue(line []byte, v slog.Value, timeFormat string) []byte {
	switch v.Kind() {
	case slog.KindString:
		return appendField(line, v.String())
	case slog.KindTime:
		return appendField(line, v.Time().Local().Format(timeFormat))
	case slog.KindDuration:
		return append(line, v.Duration().String()...)
	case slog.KindBool:
		return strconv.AppendBool(line, v.Bool())
	case slog.KindInt64:
		return strconv.AppendInt(line, v.Int64(), 10)
	case slog.KindUint64:
		return strconv.AppendUint(line, v.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.AppendFloat(line, v.Float64(), 'f', -1, 64)
	}
	switch value := v.Any().(type) {
	case error:
		return appendField(line, value.Error())
	case nil:
		return append(line, "null"...)
	default:
		return appendField(line, fmt.Sprint(value))
	}
}

func appendField(line []byte, s string) []byte {
	if s == "" {
		return append(line, '"', '"')
	}
	for _, r := range s {
		if r <= ' ' || r == '=' || r == '"' || !strconv.IsPrint(r) {
			return strconv.AppendQuote(line, s)
		}
	}
	return append(line, s...)
}

func appendMessage(line []byte, s string) []byte {
	for _, r := range s {
		if !strconv.IsPrint(r) {
			return strconv.AppendQuote(line, s)
		}
	}
	return append(line, s...)
}
