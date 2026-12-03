package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// followerForwarder stands for a follower node: it is never the leader and
// records the body it is asked to forward.
type followerForwarder struct {
	forwarded []byte
	calls     int
}

func (f *followerForwarder) ForwardWrite(_ context.Context, _ string, _ string, body []byte, _ http.Header) (int, []byte, http.Header, error) {
	f.calls++
	f.forwarded = body
	return http.StatusCreated, nil, http.Header{}, nil
}

func (f *followerForwarder) NodeID() string      { return "node-2" }
func (f *followerForwarder) CommitIndex() uint64 { return 1 }
func (f *followerForwarder) IsLeader() bool      { return false }

// forwardBodyLimit is the largest body a follower forwards to the leader:
// 64 MiB, the largest body limit of the write handlers.
const forwardBodyLimit = 64 << 20

func serveFollowerWrite(f *followerForwarder, body []byte) *httptest.ResponseRecorder {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot) // a follower must not serve the write itself
	})
	h := WriteForwardMiddleware(f)(next)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/blocklists", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWriteForwardForwardsBodyUnderLimitUnchanged(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 5<<20)
	f := &followerForwarder{}
	rec := serveFollowerWrite(f, body)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want the leader's 201: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(f.forwarded, body) {
		t.Fatalf("forwarded %d bytes, want the %d bytes sent", len(f.forwarded), len(body))
	}
}

func TestWriteForwardRefusesBodyOverLimit(t *testing.T) {
	body := bytes.Repeat([]byte("x"), forwardBodyLimit+1)
	f := &followerForwarder{}
	rec := serveFollowerWrite(f, body)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if f.calls != 0 {
		t.Fatalf("a body over the limit was forwarded to the leader (%d bytes)", len(f.forwarded))
	}
}
