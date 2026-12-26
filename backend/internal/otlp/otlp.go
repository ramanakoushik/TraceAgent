// Package otlp converts OpenTelemetry log records exported by Claude Code and
// Gemini CLI into TraceAgent events.
package otlp

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"traceagent/internal/event"
)

// MaxBody bounds an uncompressed OTLP request.
const MaxBody = 16 << 20

// ErrMediaType means the request is neither protobuf nor JSON.
var ErrMediaType = errors.New("content type must be application/x-protobuf or application/json")

// ReadLogs decodes an OTLP/HTTP logs request.
func ReadLogs(r *http.Request) (*collogs.ExportLogsServiceRequest, bool, error) {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	isJSON := mt == "application/json"
	if !isJSON && mt != "application/x-protobuf" {
		return nil, false, ErrMediaType
	}
	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		z, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, isJSON, err
		}
		defer z.Close()
		body = z
	}
	b, err := io.ReadAll(io.LimitReader(body, MaxBody+1))
	if err != nil {
		return nil, isJSON, err
	}
	if len(b) > MaxBody {
		return nil, isJSON, errors.New("request too large")
	}
	req := &collogs.ExportLogsServiceRequest{}
	if isJSON {
		err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(b, req)
	} else {
		err = proto.Unmarshal(b, req)
	}
	return req, isJSON, err
}

// WriteOK writes an empty OTLP success response.
func WriteOK(w http.ResponseWriter, isJSON bool) {
	if isJSON {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
}

// Convert extracts the events TraceAgent records. Other log records are
// ignored. Event ids are derived from the record, so a re-sent export is
// recognised as a duplicate.
func Convert(req *collogs.ExportLogsServiceRequest, now time.Time) []event.Envelope {
	var out []event.Envelope
	for _, rl := range req.GetResourceLogs() {
		ra := attrs(rl.GetResource().GetAttributes())
		for _, sl := range rl.GetScopeLogs() {
			for i, rec := range sl.GetLogRecords() {
				a := attrs(rec.GetAttributes())
				name := s(a, "event.name")
				if name == "" {
					name = rec.GetEventName()
				}
				if name == "" {
					name = rec.GetBody().GetStringValue()
				}
				tool := toolName(name, s(ra, "service.name"))
				if j := strings.LastIndexByte(name, '.'); j >= 0 {
					name = name[j+1:]
				}
				sid := s(a, "session.id")
				if sid == "" {
					sid = s(ra, "session.id")
				}
				if tool == "" || sid == "" {
					continue
				}
				at := now
				if ns := rec.GetTimeUnixNano(); ns > 0 {
					at = time.Unix(0, int64(ns)).UTC()
				} else if ts, err := time.Parse(time.RFC3339, s(a, "event.timestamp")); err == nil {
					at = ts.UTC()
				}
				id := func(kind string) string {
					key := fmt.Sprintf("%s|%s|%s|%d|%s|%s|%d", sid, kind, name, at.UnixNano(), s(a, "event.sequence"), s(a, "prompt_id"), i)
					return uuid.NewSHA1(uuid.NameSpaceOID, []byte("traceagent:otlp:"+key)).String()
				}
				for _, e := range convert(name, a) {
					e.EventID, e.SessionID, e.Tool, e.OccurredAt = id(e.Event), event.SessionUUID(sid), tool, at
					out = append(out, e)
				}
			}
		}
	}
	return out
}

func toolName(eventName, service string) string {
	switch {
	case strings.HasPrefix(eventName, "gemini_cli.") || service == "gemini-cli":
		return "Gemini CLI"
	case strings.HasPrefix(eventName, "claude_code.") || strings.HasPrefix(service, "claude-code"):
		return "Claude Code"
	}
	return ""
}

func convert(name string, a map[string]any) []event.Envelope {
	switch name {
	case "user_prompt":
		p := map[string]any{"prompt": s(a, "prompt")}
		if n, ok := f(a, "prompt_length"); ok {
			p["length"] = n
		}
		return []event.Envelope{{Event: event.KindPrompt, Payload: p}}
	case "assistant_response":
		return []event.Envelope{{Event: event.KindResponse, Model: mainModel(a), Payload: map[string]any{"text": s(a, "response")}}}
	case "api_request": // Claude Code; Gemini's event of the same name precedes its api_response
		if _, ok := f(a, "input_tokens"); !ok {
			return nil
		}
		p := pick(a, map[string]string{"input_tokens": "input_tokens", "output_tokens": "output_tokens", "cache_read_tokens": "cache_read_tokens",
			"cache_creation_tokens": "cache_creation_tokens", "duration_ms": "duration_ms", "cost_usd": "cost_usd"})
		p["model"], p["query_source"] = s(a, "model"), s(a, "query_source")
		return []event.Envelope{{Event: event.KindRequest, Model: mainModel(a), Payload: p}}
	case "api_response": // Gemini CLI
		p := pick(a, map[string]string{"input_token_count": "input_tokens", "output_token_count": "output_tokens",
			"cached_content_token_count": "cache_read_tokens", "duration_ms": "duration_ms"})
		p["model"] = s(a, "model")
		out := []event.Envelope{{Event: event.KindRequest, Model: s(a, "model"), Payload: p}}
		if text := responseText(s(a, "response_text")); text != "" {
			out = append(out, event.Envelope{Event: event.KindResponse, Model: s(a, "model"), Payload: map[string]any{"text": text}})
		}
		return out
	case "tool_result": // Claude Code
		return toolCall(a, "tool_name", "tool_input")
	case "tool_call": // Gemini CLI
		return toolCall(a, "function_name", "function_args")
	}
	return nil
}

func toolCall(a map[string]any, nameKey, inputKey string) []event.Envelope {
	name := s(a, nameKey)
	if name == "" {
		return nil
	}
	in := jsonObj(a[inputKey])
	if params := jsonObj(a["tool_parameters"]); len(params) > 0 {
		if in == nil {
			in = map[string]any{}
		}
		if c := s(params, "full_command"); c != "" { // tool_input may be shortened
			in["command"] = c
		}
	}
	p := map[string]any{"tool_name": name, "tool_input": in}
	if id := s(a, "tool_use_id"); id != "" {
		p["tool_use_id"] = id
	}
	if d, ok := f(a, "duration_ms"); ok {
		p["duration_ms"] = d
	}
	kind := event.KindToolResult
	if s(a, "success") == "false" {
		kind = event.KindToolError
		msg := s(a, "error")
		if msg == "" {
			msg = s(a, "error_type")
		}
		p["error"] = msg
	}
	return []event.Envelope{{Event: kind, Payload: p}}
}

// mainModel returns the model only for the main conversation. Subagents and
// background requests use other models without the session's model changing.
func mainModel(a map[string]any) string {
	q := s(a, "query_source")
	if q == "" || q == "sdk" || strings.HasPrefix(q, "repl_main_thread") {
		return s(a, "model")
	}
	return ""
}

// responseText collects the text parts of a Gemini API response body.
func responseText(raw string) string {
	var v any
	if raw == "" {
		return ""
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return raw
	}
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if t, ok := x["text"].(string); ok && x["thought"] != true {
				b.WriteString(t)
			}
			for _, k := range []string{"candidates", "content", "parts"} {
				walk(x[k])
			}
		}
	}
	walk(v)
	return b.String()
}

func jsonObj(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return x
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(x), &m) == nil {
			return m
		}
		if x != "" { // shortened JSON no longer parses; keep it readable
			return map[string]any{"raw": x}
		}
	}
	return nil
}

func pick(a map[string]any, keys map[string]string) map[string]any {
	p := map[string]any{}
	for from, to := range keys {
		if n, ok := f(a, from); ok {
			p[to] = n
		}
	}
	return p
}

func attrs(kvs []*common.KeyValue) map[string]any {
	m := make(map[string]any, len(kvs))
	for _, kv := range kvs {
		m[kv.GetKey()] = value(kv.GetValue())
	}
	return m
}

func value(v *common.AnyValue) any {
	switch x := v.GetValue().(type) {
	case *common.AnyValue_StringValue:
		return x.StringValue
	case *common.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *common.AnyValue_IntValue:
		return float64(x.IntValue)
	case *common.AnyValue_DoubleValue:
		return x.DoubleValue
	case *common.AnyValue_ArrayValue:
		l := []any{}
		for _, e := range x.ArrayValue.GetValues() {
			l = append(l, value(e))
		}
		return l
	case *common.AnyValue_KvlistValue:
		return attrs(x.KvlistValue.GetValues())
	}
	return nil
}

func s(m map[string]any, k string) string {
	switch x := m[k].(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func f(m map[string]any, k string) (float64, bool) {
	switch x := m[k].(type) {
	case float64:
		return x, true
	case string:
		n, err := strconv.ParseFloat(x, 64)
		return n, err == nil
	}
	return 0, false
}
