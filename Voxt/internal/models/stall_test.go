package models

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWithStallTimeoutAbortsHungBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial-chunk"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	client := withStallTimeout(srv.Client(), 120*time.Millisecond)
	start := time.Now()
	resp, err := client.Get(srv.URL + "/blob")
	if err != nil {
		t.Fatalf("GET headers failed unexpectedly: %v", err)
	}
	defer resp.Body.Close()

	buf, err := io.ReadAll(resp.Body)
	if err == nil {
		t.Fatal("expected stall error from hung body, got nil")
	}
	if !strings.Contains(err.Error(), "download stalled") {
		t.Fatalf("expected download stalled error, got: %v", err)
	}
	if string(buf) != "partial-chunk" {
		t.Fatalf("expected initial chunk before stall, got %q", buf)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stall timeout took too long: %v", elapsed)
	}
}

func TestWithStallTimeoutAbortsHungHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	client := withStallTimeout(srv.Client(), 120*time.Millisecond)
	start := time.Now()
	resp, err := client.Get(srv.URL + "/hang")
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected stall error from hung headers, got nil")
	}
	if !strings.Contains(err.Error(), "download stalled") {
		t.Fatalf("expected download stalled error, got: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("header stall timeout took too long: %v", elapsed)
	}
}

func TestWithStallTimeoutAllowsHealthyDownload(t *testing.T) {
	const want = "complete-model-payload"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(want))
	}))
	defer srv.Close()

	client := withStallTimeout(srv.Client(), time.Second)
	resp, err := client.Get(srv.URL + "/ok")
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	defer resp.Body.Close()

	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
