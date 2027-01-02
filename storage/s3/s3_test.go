package s3

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/log"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/pkg/s3"
)

// fakeBucket is a minimal object store: HEAD reports existence, a conditional
// PUT on an existing key answers 412 like S3 does, a plain PUT always wins.
type fakeBucket struct {
	mu      sync.Mutex
	objects map[string]string
}

func (b *fakeBucket) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		switch r.Method {
		case http.MethodHead:
			b.mu.Lock()
			content, ok := b.objects[key]
			b.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			b.mu.Lock()
			delete(b.objects, key)
			b.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPut:
			if source := r.Header.Get("x-amz-copy-source"); source != "" {
				b.copyObject(w, r, key, source)
				return
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			if _, exists := b.objects[key]; exists && r.Header.Get("If-None-Match") == "*" {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			b.objects[key] = string(body)
			w.Header().Set("ETag", `"etag"`)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

// copyObject answers a server-side copy, honouring the conditional header the
// same way S3 does.
func (b *fakeBucket) copyObject(w http.ResponseWriter, r *http.Request, key, source string) {
	sourceKey, err := url.PathUnescape(strings.TrimPrefix(source, "/bucket/"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	content, ok := b.objects[sourceKey]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if _, exists := b.objects[key]; exists && r.Header.Get("x-amz-copy-source-if-none-match") == "*" {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	b.objects[key] = content
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("<CopyObjectResult></CopyObjectResult>"))
}

func newFakeS3(t *testing.T) (*S3, *fakeBucket) {
	t.Helper()
	bucket := &fakeBucket{objects: make(map[string]string)}
	server := httptest.NewServer(bucket.handler())
	t.Cleanup(server.Close)
	return newS3Against(t, server.URL), bucket
}

func newS3Against(t *testing.T, endpoint string) *S3 {
	t.Helper()
	client, err := s3.NewClient(&s3.Config{
		Endpoint:        endpoint,
		Region:          "us-east-1",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		BucketName:      "bucket",
		PathStyle:       true,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return &S3{
		config: storconfig.S3StorageConfig{BaseConfig: storconfig.BaseConfig{Name: "s3"}},
		client: client,
		logger: log.New(io.Discard),
	}
}

func TestSaveWithPathReturnsTheFreeCandidate(t *testing.T) {
	st, bucket := newFakeS3(t)
	bucket.objects["album/photo.jpg"] = "already here"

	stored, err := st.SaveWithPath(context.Background(), strings.NewReader("second"), "album/photo.jpg")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if stored != "album/photo_1.jpg" {
		t.Fatalf("stored path = %q, want album/photo_1.jpg", stored)
	}
	if got := bucket.objects["album/photo_1.jpg"]; got != "second" {
		t.Fatalf("candidate content = %q, want second", got)
	}
	if got := bucket.objects["album/photo.jpg"]; got != "already here" {
		t.Fatalf("original object was replaced: %q", got)
	}
}

// TestSaveWithPathRetriesWhenTheChosenKeyIsTaken simulates losing the race: the
// pre-flight check sees the key free, another writer publishes it before the
// conditional PUT, and the save must move to the next candidate instead of
// failing.
func TestSaveWithPathRetriesWhenTheChosenKeyIsTaken(t *testing.T) {
	var mu sync.Mutex
	objects := map[string]string{}
	heads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		switch r.Method {
		case http.MethodHead:
			mu.Lock()
			exists := false
			if key == "race.txt" {
				heads++
				// Free on the pre-flight probe, taken afterwards.
				exists = heads > 1
			}
			mu.Unlock()
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			mu.Lock()
			defer mu.Unlock()
			if key == "race.txt" && r.Header.Get("If-None-Match") == "*" {
				objects[key] = "someone else"
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			objects[key] = string(body)
			w.Header().Set("ETag", `"etag"`)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	st := newS3Against(t, server.URL)

	stored, err := st.SaveWithPath(context.Background(), strings.NewReader("contents"), "race.txt")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if stored != "race_1.txt" {
		t.Fatalf("stored path = %q, want race_1.txt", stored)
	}
	if got := objects["race_1.txt"]; got != "contents" {
		t.Fatalf("retried candidate content = %q, want contents", got)
	}
	if got := objects["race.txt"]; got != "someone else" {
		t.Fatalf("the key that was taken got overwritten: %q", got)
	}
}
