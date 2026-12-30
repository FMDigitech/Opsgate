package backup

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestS3ClientPutGetDeleteAndSigV4(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	var seenAuth []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261215/eu-west-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=") {
			http.Error(w, "bad auth: "+auth, http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		seenAuth = append(seenAuth, auth)
		switch r.Method {
		case http.MethodHead:
			if r.URL.Path != "/opsgate-bkp" {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	c := &S3Client{
		Endpoint:  srv.URL,
		Region:    "eu-west-1",
		Bucket:    "opsgate-bkp",
		Prefix:    "prod/",
		AccessKey: "AKIAEXAMPLE",
		SecretKey: "secret-key-value",
		PathStyle: true,
		now:       func() time.Time { return time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC) },
	}
	ctx := context.Background()
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	payload := []byte("hello encrypted backup payload")
	if err := c.Put(ctx, "job-1/run-1.sql.gz.enc", bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("Put: %v", err)
	}
	var got bytes.Buffer
	if err := c.Get(ctx, "job-1/run-1.sql.gz.enc", &got); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("payload mismatch: got %q", got.String())
	}
	if err := c.Delete(ctx, "job-1/run-1.sql.gz.enc"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := c.Get(ctx, "job-1/run-1.sql.gz.enc", &bytes.Buffer{}); err == nil {
		t.Fatal("expected error after delete")
	}
}
