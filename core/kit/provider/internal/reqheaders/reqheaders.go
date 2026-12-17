// Package reqheaders builds the conventional observability headers sent on
// model HTTP requests: W3C trace context, session/request correlation headers,
// User-Agent, and operator-configured header templates.
//
// It lives inside core/kit/provider so every protocol adapter shares one
// definition of the header shape without making it part of the public API.
package reqheaders

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/niq-run/niq/core/itfs/llm"
)

// UserAgent is the default product token identifying niq to gateways. An
// explicitly configured User-Agent header still overrides it.
const UserAgent = "niq"

const (
	headerSessionID       = "x-session-id"
	headerVendorSessionID = "x-niq-session-id"
	headerRequestID       = "x-request-id"
	headerTraceID         = "x-niq-trace-id"
	headerRequestKind     = "x-niq-request-kind"
	headerTraceparent     = "traceparent"
)

// Apply sets the automatic observability headers (when auto is true) and then
// applies configured headers last so operator configuration can override any
// automatic value. Per-request values are generated once per call, so retries
// issued as separate HTTP requests get fresh traceparent parent-id and
// x-request-id values while keeping the same session and trace.
//
// Configured header values may reference request metadata:
//
//	${worker.id}       header-safe worker identity
//	${session.id}      stable session identity
//	${trace.id}        raw niq trace id (causal turn/trace)
//	${request.id}      per-request id (same as x-request-id unless overridden)
//	${request.kind}    reason | compaction
func Apply(h http.Header, meta *llm.RequestMeta, configured map[string]string, auto bool) {
	var workerID, sessionID, traceID, requestKind string
	if meta != nil {
		workerID = meta.WorkerID
		sessionID = meta.SessionID
		traceID = meta.TraceID
		requestKind = meta.RequestKind
	}
	requestID := newRequestID()

	if auto {
		h.Set("User-Agent", UserAgent)
	}
	if auto && meta != nil {
		trace := traceHex(traceID)
		span := randomHex(8)
		h.Set(headerTraceparent, "00-"+trace+"-"+span+"-01")
		if traceID != "" {
			h.Set(headerTraceID, escapeValue(traceID))
		}
		if sessionID != "" {
			safeSession := escapeValue(sessionID)
			h.Set(headerSessionID, safeSession)
			h.Set(headerVendorSessionID, safeSession)
		}
		h.Set(headerRequestID, requestID)
		if requestKind != "" {
			h.Set(headerRequestKind, escapeValue(requestKind))
		}
	}

	if len(configured) > 0 {
		replacer := strings.NewReplacer(
			"${worker.id}", escapeValue(workerID),
			"${session.id}", escapeValue(sessionID),
			"${trace.id}", escapeValue(traceID),
			"${request.id}", requestID,
			"${request.kind}", escapeValue(requestKind),
		)
		for k, v := range configured {
			h.Set(k, replacer.Replace(v))
		}
	}
}

// traceHex turns a niq trace id into the 32-hex W3C trace-id. A UUID (with or
// without dashes) maps losslessly by removing dashes; any other non-empty id is
// hashed so the same trace still groups its requests; an empty id gets a fresh
// random trace so traceparent is always valid.
func traceHex(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s != "" {
		compact := strings.ReplaceAll(s, "-", "")
		if len(compact) == 32 && isHex(compact) && !isZeroHex(compact) {
			return compact
		}
		sum := sha256.Sum256([]byte(raw))
		out := hex.EncodeToString(sum[:16])
		if isZeroHex(out) {
			out = "00000000000000000000000000000001"
		}
		return out
	}
	for {
		out := randomHex(16)
		if !isZeroHex(out) {
			return out
		}
	}
}

func newRequestID() string {
	if id, err := uuid.NewV7(); err == nil {
		return id.String()
	}
	return uuid.NewString()
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand.Read does not fail on supported platforms; keep the
		// request going with a time-derived fallback if it ever does.
		sum := sha256.Sum256([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
		copy(b, sum[:])
	}
	for isZeroBytes(b) {
		b[len(b)-1] = 1
	}
	return hex.EncodeToString(b)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func isZeroHex(s string) bool { return strings.Trim(s, "0") == "" }

func isZeroBytes(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// escapeValue percent-encodes any byte outside the unreserved header-safe set
// so raw worker ids (which may contain unicode or punctuation) cannot produce
// an invalid HTTP header value or break a template.
func escapeValue(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}
