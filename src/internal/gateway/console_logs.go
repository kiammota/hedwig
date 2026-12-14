package gateway

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ConsoleLogEvent is a sanitized application log entry exposed to authenticated console users.
type ConsoleLogEvent struct {
	Time    time.Time         `json:"time"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// ConsoleLogBuffer keeps a bounded in-memory copy of selected structured log fields.
type ConsoleLogBuffer struct {
	mu       sync.RWMutex
	entries  []ConsoleLogEvent
	capacity int
	start    int
	size     int
}

// NewConsoleLogBuffer creates a bounded log buffer. Invalid capacities use 500 entries.
func NewConsoleLogBuffer(capacity int) *ConsoleLogBuffer {
	if capacity < 1 {
		capacity = 500
	}
	if capacity > 5000 {
		capacity = 5000
	}
	return &ConsoleLogBuffer{capacity: capacity, entries: make([]ConsoleLogEvent, capacity)}
}

var consoleLogFieldAllowlist = map[string]struct{}{
	"method": {}, "route": {}, "service": {}, "status": {}, "duration_ms": {},
	"provider": {}, "result": {}, "channel": {}, "operation": {}, "delivery_id": {},
	"template": {}, "locale": {}, "state": {}, "build_type": {}, "source": {},
	"port": {}, "security": {}, "timeout": {}, "api_version": {},
	"allow_defaults": {}, "connection_state": {},
}

type consoleLogAttr struct {
	attr   slog.Attr
	groups []string
}

// NewConsoleLogHandler mirrors records to output and retains sanitized entries for the console.
func NewConsoleLogHandler(buffer *ConsoleLogBuffer, output slog.Handler) slog.Handler {
	if output == nil {
		output = slog.NewTextHandler(io.Discard, nil)
	}
	return &consoleLogHandler{buffer: buffer, output: output}
}

type consoleLogHandler struct {
	buffer *ConsoleLogBuffer
	output slog.Handler
	attrs  []consoleLogAttr
	groups []string
}

func (h *consoleLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.output.Enabled(ctx, level)
}

func (h *consoleLogHandler) Handle(ctx context.Context, record slog.Record) error {
	err := h.output.Handle(ctx, record)
	if h.buffer != nil {
		fields := make(map[string]string)
		for _, item := range h.attrs {
			captureConsoleLogAttr(fields, item.attr, item.groups)
		}
		record.Attrs(func(attr slog.Attr) bool {
			captureConsoleLogAttr(fields, attr, h.groups)
			return true
		})
		loggedAt := record.Time
		if loggedAt.IsZero() {
			loggedAt = time.Now()
		}
		h.buffer.append(ConsoleLogEvent{
			Time:    loggedAt,
			Level:   strings.ToLower(record.Level.String()),
			Message: record.Message,
			Fields:  fields,
		})
	}
	return err
}

func (h *consoleLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	captured := append([]consoleLogAttr(nil), h.attrs...)
	for _, attr := range attrs {
		captured = append(captured, consoleLogAttr{attr: attr, groups: append([]string(nil), h.groups...)})
	}
	return &consoleLogHandler{
		buffer: h.buffer,
		output: h.output.WithAttrs(attrs),
		attrs:  captured,
		groups: append([]string(nil), h.groups...),
	}
}

func (h *consoleLogHandler) WithGroup(name string) slog.Handler {
	groups := append([]string(nil), h.groups...)
	if name != "" {
		groups = append(groups, name)
	}
	return &consoleLogHandler{
		buffer: h.buffer,
		output: h.output.WithGroup(name),
		attrs:  append([]consoleLogAttr(nil), h.attrs...),
		groups: groups,
	}
}

func captureConsoleLogAttr(fields map[string]string, attr slog.Attr, groups []string) {
	attr.Value = attr.Value.Resolve()
	if attr.Value.Kind() == slog.KindGroup {
		nested := append(append([]string(nil), groups...), attr.Key)
		for _, child := range attr.Value.Group() {
			captureConsoleLogAttr(fields, child, nested)
		}
		return
	}
	if _, ok := consoleLogFieldAllowlist[attr.Key]; !ok || attr.Key == "" {
		return
	}
	key := attr.Key
	if len(groups) > 0 {
		key = strings.Join(append(append([]string(nil), groups...), attr.Key), ".")
	}
	fields[key] = consoleLogValueString(attr.Value)
}

func consoleLogValueString(value slog.Value) string {
	switch value.Kind() {
	case slog.KindString:
		return value.String()
	case slog.KindBool:
		return strconv.FormatBool(value.Bool())
	case slog.KindInt64:
		return strconv.FormatInt(value.Int64(), 10)
	case slog.KindUint64:
		return strconv.FormatUint(value.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.FormatFloat(value.Float64(), 'f', -1, 64)
	case slog.KindDuration:
		return value.Duration().String()
	case slog.KindTime:
		return value.Time().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(value.Any())
	}
}

func (b *ConsoleLogBuffer) append(entry ConsoleLogEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.capacity < 1 {
		return
	}

	if b.size < b.capacity {
		index := (b.start + b.size) % b.capacity
		b.entries[index] = entry
		b.size++
		return
	}

	b.entries[b.start] = entry
	b.start = (b.start + 1) % b.capacity
}

func (b *ConsoleLogBuffer) count() int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.size
}

func (b *ConsoleLogBuffer) list(limit int, level, query string) ([]ConsoleLogEvent, int) {
	if b == nil {
		return []ConsoleLogEvent{}, 0
	}
	if limit < 1 || limit > 500 {
		limit = 150
	}
	level = strings.ToLower(strings.TrimSpace(level))
	query = strings.ToLower(strings.TrimSpace(query))

	b.mu.RLock()
	defer b.mu.RUnlock()

	matched := make([]ConsoleLogEvent, 0, min(limit, b.size))
	total := 0
	for i := b.size - 1; i >= 0; i-- {
		index := (b.start + i) % b.capacity
		entry := b.entries[index]
		if level != "" && level != "all" && entry.Level != level {
			continue
		}
		if query != "" && !consoleLogEntryContains(entry, query) {
			continue
		}
		total++
		if len(matched) < limit {
			copyEntry := entry
			if len(entry.Fields) > 0 {
				copyEntry.Fields = make(map[string]string, len(entry.Fields))
				for key, value := range entry.Fields {
					copyEntry.Fields[key] = value
				}
			}
			matched = append(matched, copyEntry)
		}
	}
	return matched, total
}

func consoleLogEntryContains(entry ConsoleLogEvent, query string) bool {
	if strings.Contains(strings.ToLower(entry.Message), query) || strings.Contains(entry.Level, query) {
		return true
	}
	for key, value := range entry.Fields {
		if strings.Contains(strings.ToLower(key), query) || strings.Contains(strings.ToLower(value), query) {
			return true
		}
	}
	return false
}

func (s *server) consoleLogs(w http.ResponseWriter, r *http.Request) {
	limit := 150
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	entries, total := s.logBuffer.list(limit, r.URL.Query().Get("level"), r.URL.Query().Get("q"))
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    entries,
		"total":    total,
		"retained": s.logBuffer.count(),
	})
}
