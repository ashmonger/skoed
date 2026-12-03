package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The audit middleware wraps every authenticated write, so the body it
// passes on is the body the handler decodes. It must pass on the whole
// body, whatever its size; only the copy it keeps for the audit record may
// be bounded. FS-BlocklistAddManual: an inline blocklist of 1,000 domains is
// a ~30 KB body.

// inlineBlocklistBody returns the create body of an inline blocklist of n
// domains, as an operator would send it to POST /api/v1/blocklists.
func inlineBlocklistBody(t *testing.T, n int) []byte {
	t.Helper()
	domains := make([]string, n)
	for i := range domains {
		domains[i] = fmt.Sprintf("d%04d.blocked.example.com", i)
	}
	body, err := json.Marshal(map[string]any{
		"id":      "big",
		"name":    "big",
		"source":  map[string]string{"type": "inline"},
		"domains": domains,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// decodingHandler decodes the body the way the API handlers do
// (`decodeJSON`: 4 MiB `http.MaxBytesReader`, then `json.Decoder`) and
// answers 400 "invalid JSON" when that fails. On success it records the
// domains it decoded.
func decodingHandler(got *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		var req struct {
			Domains []string `json:"domains"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		*got = req.Domains
		w.WriteHeader(http.StatusCreated)
	})
}

func TestAuditMiddlewarePassesLargeJSONBodyToHandler(t *testing.T) {
	body := inlineBlocklistBody(t, 1000)
	if len(body) <= 8*1024 {
		t.Fatalf("test body is %d bytes, want more than 8 KB", len(body))
	}

	var got []string
	h := (&App{}).auditMiddleware(decodingHandler(&got))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/blocklists", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if len(got) != 1000 || got[999] != "d0999.blocked.example.com" {
		t.Fatalf("handler decoded %d domains, want 1000 ending with d0999.blocked.example.com", len(got))
	}
}

// brokenBody returns its data, then fails once with err, as a request body
// does when the client disconnects in the middle of the upload. Later reads
// return io.EOF: the error is not repeated (`bufio.Reader` clears its error
// once it has returned it), so a reader that comes after it sees a body that
// ends early.
type brokenBody struct {
	data     []byte
	err      error
	returned bool
}

func (b *brokenBody) Read(p []byte) (int, error) {
	if len(b.data) == 0 {
		if b.returned {
			return 0, io.EOF
		}
		b.returned = true
		return 0, b.err
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

// When reading the body fails during the audit copy, the handler sees the
// same error after the bytes read so far, not a body that ends early.
func TestAuditMiddlewarePassesBodyReadErrorToHandler(t *testing.T) {
	readErr := errors.New("connection reset by peer")

	var seen []byte
	var gotErr error
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, gotErr = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusBadRequest)
	})
	h := (&App{}).auditMiddleware(next)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/blocklists",
		&brokenBody{data: []byte(`{"id":"cut`), err: readErr})
	h.ServeHTTP(httptest.NewRecorder(), req)

	if !errors.Is(gotErr, readErr) {
		t.Fatalf("handler read error = %v, want %v", gotErr, readErr)
	}
	if string(seen) != `{"id":"cut` {
		t.Fatalf("handler read %q before the error, want %q", seen, `{"id":"cut`)
	}
}

// A body larger than the copy kept for the audit record still reaches the
// handler byte for byte, so the handler's own size limit, not the audit
// middleware, decides what is refused.
func TestAuditMiddlewarePassesBodyBeyondAuditCopyUnchanged(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 5<<20)

	var seen []byte
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		seen = b
		w.WriteHeader(http.StatusNoContent)
	})
	h := (&App{}).auditMiddleware(next)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/blockpage/template", bytes.NewReader(body))
	h.ServeHTTP(httptest.NewRecorder(), req)

	if !bytes.Equal(seen, body) {
		t.Fatalf("handler read %d bytes, want the %d bytes sent", len(seen), len(body))
	}
}
