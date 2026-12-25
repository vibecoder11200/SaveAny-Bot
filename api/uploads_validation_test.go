package api

import (
	"fmt"
	"net"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCreateUploadValidation covers the request checks that run before any
// staging or task creation: a rejected request must not consume the body.
func TestCreateUploadValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		want  string
	}{
		{name: "missing storage", query: "filename=a.txt", want: "storage_id is required"},
		{name: "non-numeric storage", query: "storage_id=x&filename=a.txt", want: "storage_id is required"},
		{name: "missing filename", query: "storage_id=1", want: "filename is required"},
		{name: "absolute path", query: "storage_id=1&filename=a.txt&path=%2Fetc", want: "path must stay inside the target storage"},
		{name: "dot dot path", query: "storage_id=1&filename=a.txt&path=..%2Fsecret", want: "path must stay inside the target storage"},
		{name: "backslash traversal", query: "storage_id=1&filename=a.txt&path=..%5Csecret", want: "path must stay inside the target storage"},
		{name: "invalid overwrite", query: "storage_id=1&filename=a.txt&overwrite=maybe", want: "overwrite must be a boolean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads?"+tc.query, strings.NewReader("payload"))
			rec := httptest.NewRecorder()
			s.createUpload(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("body = %s, want %q", rec.Body.String(), tc.want)
			}
		})
	}
}

// TestReceiveUploadRejectsIncompleteAndOversizeBodies proves the handler's
// error mapping inputs: a short body never publishes the payload, and a body
// over the configured limit reports http.MaxBytesError. A real server is
// required because receiveUpload installs a read deadline, which the
// in-memory recorder cannot support.
func TestReceiveUploadRejectsIncompleteAndOversizeBodies(t *testing.T) {
	newServer := func(t *testing.T, payload string, maxBytes int64) (string, <-chan error) {
		t.Helper()
		result := make(chan error, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, err := receiveUpload(w, r, payload, maxBytes, 5*time.Second)
			result <- err
		}))
		t.Cleanup(server.Close)
		return server.URL, result
	}

	t.Run("short body", func(t *testing.T) {
		payload := filepath.Join(t.TempDir(), "payload")
		url, result := newServer(t, payload, 100)
		conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := fmt.Fprint(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 10\r\nConnection: close\r\n\r\nabc"); err != nil {
			t.Fatal(err)
		}
		// Deliver the short body's EOF; the declared length still says 10.
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, errIncompleteUpload) {
			t.Fatalf("receiveUpload = %v, want errIncompleteUpload", err)
		}
		if _, statErr := os.Stat(payload); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("incomplete upload published the payload: %v", statErr)
		}
	})

	t.Run("oversize body", func(t *testing.T) {
		payload := filepath.Join(t.TempDir(), "payload")
		url, result := newServer(t, payload, 100)
		resp, err := http.Post(url, "application/octet-stream", strings.NewReader(strings.Repeat("x", 200)))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		var maxErr *http.MaxBytesError
		if err := <-result; !errors.As(err, &maxErr) {
			t.Fatalf("receiveUpload = %v, want *http.MaxBytesError", err)
		}
		if _, statErr := os.Stat(payload); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("oversize upload published the payload: %v", statErr)
		}
	})
}
