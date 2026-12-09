package gosip

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// closableBody is a response body which fails reads once closed, like a network body
type closableBody struct {
	mu     sync.Mutex
	r      io.Reader
	closed bool
}

func (b *closableBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, errors.New("read on closed body")
	}
	return b.r.Read(p)
}

func (b *closableBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

func fakeResponse(req *http.Request, statusCode int, body string) *http.Response {
	return &http.Response{
		StatusCode: statusCode,
		Status:     fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
		Header:     http.Header{},
		Body:       &closableBody{r: strings.NewReader(body)},
		Request:    req,
	}
}

// trailerAtEOF sets a trailer value once the body is read
type trailerAtEOF struct {
	io.Reader
	trailer http.Header
}

func (b *trailerAtEOF) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.trailer.Set("X-Checksum", "late")
	}
	return n, err
}

// onlyReader hides other interfaces (e.g. io.WriterTo) so http.NewRequest can't measure the body
type onlyReader struct{ io.Reader }

// trackedReader records whether it was closed
type trackedReader struct {
	io.Reader
	closed atomic.Bool
}

func (r *trackedReader) Close() error { r.closed.Store(true); return nil }

func TestRequestBody(t *testing.T) {
	t.Run("StreamIsNotRetried", func(t *testing.T) {
		payload := bytes.Repeat([]byte("x"), int(maxReplayBytes)+1024)
		var attempts int32
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: "http://sp"}}
		client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			atomic.AddInt32(&attempts, 1)
			_, _ = io.ReadFull(req.Body, make([]byte, 1024)) // server responds before reading it all
			_ = req.Body.Close()
			return fakeResponse(req, 503, "busy"), nil
		})

		for _, contentLength := range []int64{int64(len(payload)), -1} {
			atomic.StoreInt32(&attempts, 0)
			req, _ := http.NewRequest("PUT", "http://sp/_api/upload", onlyReader{bytes.NewReader(payload)})
			req.ContentLength = contentLength
			req.Header.Set("X-RequestDigest", "provided")

			resp, err := client.Execute(req)
			var spErr *SPError
			if !errors.As(err, &spErr) || resp.StatusCode != 503 {
				t.Fatalf("content length %d: expected 503 SPError, got %v", contentLength, err)
			}
			_ = resp.Body.Close()
			if n := atomic.LoadInt32(&attempts); n != 1 {
				t.Errorf("content length %d: a stream must not be replayed, attempts: %d", contentLength, n)
			}
		}
	})

	t.Run("GetBodyMakesStreamRetryable", func(t *testing.T) {
		payload := bytes.Repeat([]byte("y"), int(maxReplayBytes)+1024)
		var attempts int32
		var received int
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: "http://sp"}}
		client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			data, _ := io.ReadAll(req.Body)
			_ = req.Body.Close()
			if atomic.AddInt32(&attempts, 1) == 1 {
				return fakeResponse(req, 503, "busy"), nil
			}
			received = len(data)
			return fakeResponse(req, 200, "{}"), nil
		})

		req, _ := http.NewRequest("PUT", "http://sp/_api/upload", onlyReader{bytes.NewReader(payload)})
		req.ContentLength = int64(len(payload))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
		req.Header.Set("X-RequestDigest", "provided")

		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if received != len(payload) {
			t.Errorf("retry sent %d bytes, expected %d", received, len(payload))
		}
	})

	t.Run("UnmeasuredBodiesAreBufferedAndRetried", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			if r.Header.Get("X-Gosip-Retry") == "" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, "%d", len(data))
		}))
		defer srv.Close()

		for _, size := range []int{0, 10, int(maxReplayBytes) + 10} {
			client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}, RetryPolicies: map[int]int{503: 1}}
			src := &trackedReader{Reader: bytes.NewReader(bytes.Repeat([]byte("z"), size))}
			req, _ := http.NewRequest("POST", srv.URL+"/_api/post", src)
			req.Header.Set("X-RequestDigest", "provided")
			if req.ContentLength != 0 || req.GetBody != nil {
				t.Fatal("test body is expected to be of unknown size")
			}

			resp, err := client.Execute(req)
			if err != nil {
				t.Fatalf("size %d: %s", size, err)
			}
			data, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if string(data) != fmt.Sprintf("%d", size) {
				t.Errorf("size %d: server received %s bytes", size, data)
			}
			if !src.closed.Load() {
				t.Errorf("size %d: buffered original body is not closed", size)
			}
		}
	})

	t.Run("HookReadingBodyDoesNotTruncate", func(t *testing.T) {
		for _, size := range []int{100, int(maxReplayBytes) + 2048} {
			var received int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				received = len(data)
			}))
			client := &SPClient{
				AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL},
				Hooks: &HookHandlers{OnRequest: func(e *HookEvent) {
					_, _ = httputil.DumpRequestOut(e.Request, true) // reads and restores the body
				}},
			}
			req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", onlyReader{bytes.NewReader(bytes.Repeat([]byte("h"), size))})
			req.ContentLength = int64(size)
			req.Header.Set("X-RequestDigest", "provided")
			resp, err := client.Execute(req)
			srv.Close()
			if err != nil {
				t.Fatalf("size %d: %s", size, err)
			}
			_ = resp.Body.Close()
			if received != size {
				t.Errorf("size %d: server received %d bytes", size, received)
			}
		}
	})

	t.Run("PartiallyReadingHookDoesNotTruncate", func(t *testing.T) {
		var received string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			received = string(data)
		}))
		defer srv.Close()
		client := &SPClient{
			AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL},
			Hooks: &HookHandlers{OnRequest: func(e *HookEvent) {
				_, _ = io.ReadFull(e.Request.Body, make([]byte, 3))
			}},
		}
		for _, body := range []io.Reader{strings.NewReader("payload"), onlyReader{strings.NewReader("payload")}} {
			req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", body)
			req.Header.Set("X-RequestDigest", "provided")
			resp, err := client.Execute(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if received != "payload" {
				t.Errorf("unexpected body: %q", received)
			}
		}
	})

	t.Run("DeclaredLengthMismatchFails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer srv.Close()
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}}
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", onlyReader{bytes.NewReader(nil)})
		req.ContentLength = 50
		req.Header.Set("X-RequestDigest", "provided")
		if resp, err := client.Execute(req); err == nil {
			_ = resp.Body.Close()
			t.Error("expected a content length mismatch error")
		}
	})

	t.Run("TrailersArePreserved", func(t *testing.T) {
		var checksum string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			checksum = r.Trailer.Get("X-Checksum")
		}))
		defer srv.Close()
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}}
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", onlyReader{strings.NewReader("data")})
		req.Trailer = http.Header{"X-Checksum": {"abc"}}
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if checksum != "abc" {
			t.Errorf("trailer is lost: %q", checksum)
		}
	})

	t.Run("LateTrailersArePreserved", func(t *testing.T) {
		var checksum string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			checksum = r.Trailer.Get("X-Checksum")
		}))
		defer srv.Close()
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}}
		trailer := http.Header{"X-Checksum": nil}
		body := &trailerAtEOF{Reader: strings.NewReader("data"), trailer: trailer}
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", body)
		req.ContentLength = -1
		req.Trailer = trailer
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if checksum != "late" {
			t.Errorf("late trailer is lost: %q", checksum)
		}
	})

	t.Run("ReexecutedRequestIsConsistent", func(t *testing.T) {
		var mu sync.Mutex
		var received []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			mu.Lock()
			received = append(received, string(data))
			mu.Unlock()
			if r.URL.Path == "/_api/upload" {
				http.Redirect(w, r, "/_api/moved", http.StatusTemporaryRedirect)
			}
		}))
		defer srv.Close()
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}}
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", onlyReader{strings.NewReader("old")})
		req.ContentLength = 3
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		received = nil
		client.Hooks = &HookHandlers{OnRequest: func(e *HookEvent) {
			e.Request.Body = io.NopCloser(strings.NewReader("new"))
		}}
		resp, err = client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		// A body with GetBody is rebuilt after hooks (as it always was), the redirect gets the same content
		if fmt.Sprint(received) != "[old old]" {
			t.Errorf("unexpected bodies: %q", received)
		}
	})

	t.Run("OnRetryDoesNotConsumeBodies", func(t *testing.T) {
		var mu sync.Mutex
		var received []string
		inFlight := make(chan io.Reader, 1)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: "http://sp"}}
		client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			first := len(received) == 0
			mu.Unlock()
			if first {
				inFlight <- req.Body // the transport reads the body after responding
				mu.Lock()
				received = append(received, "")
				mu.Unlock()
				return fakeResponse(req, 503, "busy"), nil
			}
			data, _ := io.ReadAll(req.Body)
			mu.Lock()
			received = append(received, string(data))
			mu.Unlock()
			return fakeResponse(req, 200, "{}"), nil
		})
		client.Hooks = &HookHandlers{OnRetry: func(e *HookEvent) {
			_, _ = io.ReadAll(e.Request.Body)
		}}
		req, _ := http.NewRequest("PUT", "http://sp/_api/upload", strings.NewReader("payload"))
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		late, _ := io.ReadAll(<-inFlight)
		if string(late) != "payload" || received[1] != "payload" {
			t.Errorf("in-flight %q, retry %q", late, received[1])
		}
	})

	t.Run("StalledResponseDoesNotDelayRetry", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		var attempts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if atomic.AddInt32(&attempts, 1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				w.(http.Flusher).Flush()
				select { // keep the body open
				case <-release:
				case <-r.Context().Done():
				}
				return
			}
		}))
		defer srv.Close()

		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}}
		req, _ := http.NewRequest("GET", srv.URL+"/_api/web", nil)
		started := time.Now()
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if d := time.Since(started); d > 2*time.Second {
			t.Errorf("retry is delayed by the stalled body: %s", d)
		}
	})

	t.Run("HookBodiesDecideReplays", func(t *testing.T) {
		var sent []string
		var mu sync.Mutex
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: "http://sp"}}
		client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			buf := make([]byte, 2)
			n, _ := io.ReadFull(req.Body, buf) // reads a part only
			_ = req.Body.Close()
			mu.Lock()
			sent = append(sent, string(buf[:n]))
			attempt := len(sent)
			mu.Unlock()
			if attempt == 1 {
				return fakeResponse(req, 503, "busy"), nil
			}
			return fakeResponse(req, 200, "{}"), nil
		})

		// A stream attached by a hook can't be replayed
		hookStream := &HookHandlers{OnRequest: func(e *HookEvent) {
			e.Request.Body = io.NopCloser(onlyReader{strings.NewReader("abcdef")})
			e.Request.GetBody = nil
		}}
		client.Hooks = hookStream
		req, _ := http.NewRequest("PUT", "http://sp/_api/upload", nil)
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err == nil || resp.StatusCode != 503 || len(sent) != 1 {
			t.Errorf("a hook stream must not be replayed: %v %q", err, sent)
		}

		// A request with GetBody gets its body rebuilt after hooks (as it always was),
		// a body and GetBody replaced by a hook are ignored, every attempt sends the same content
		sent = nil
		client.Hooks = &HookHandlers{OnRequest: func(e *HookEvent) {
			if e.Request.Header.Get("X-Gosip-Retry") == "" {
				e.Request.Body = io.NopCloser(strings.NewReader("new"))
				e.Request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("new")), nil }
			}
		}}
		req, _ = http.NewRequest("PUT", "http://sp/_api/upload", strings.NewReader("old"))
		req.Header.Set("X-RequestDigest", "provided")
		resp, err = client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if fmt.Sprint(sent) != "[ol ol]" {
			t.Errorf("unexpected bodies: %q", sent)
		}
	})

	t.Run("HookReplacedBodyIsConsistent", func(t *testing.T) {
		var mu sync.Mutex
		var received []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			mu.Lock()
			received = append(received, string(data))
			mu.Unlock()
			if r.URL.Path == "/_api/upload" {
				http.Redirect(w, r, "/_api/moved", http.StatusTemporaryRedirect)
			}
		}))
		defer srv.Close()
		client := &SPClient{
			AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL},
			Hooks: &HookHandlers{OnRequest: func(e *HookEvent) {
				e.Request.Body = io.NopCloser(strings.NewReader("new"))
			}},
		}
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", onlyReader{strings.NewReader("old")})
		req.ContentLength = 3
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		// A body with GetBody is rebuilt after hooks (as it always was), the redirect gets the same content
		if fmt.Sprint(received) != "[old old]" {
			t.Errorf("unexpected bodies: %q", received)
		}
	})

	t.Run("HookGetBodyReplaysHookBody", func(t *testing.T) {
		var mu sync.Mutex
		var received []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			mu.Lock()
			received = append(received, string(data))
			first := len(received) == 1
			mu.Unlock()
			if first {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}))
		defer srv.Close()
		client := &SPClient{
			AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL},
			Hooks: &HookHandlers{OnRequest: func(e *HookEvent) {
				if e.Request.Header.Get("X-Gosip-Retry") != "" {
					return
				}
				used := false
				e.Request.Body = io.NopCloser(strings.NewReader("payload"))
				e.Request.ContentLength = 7
				e.Request.GetBody = func() (io.ReadCloser, error) { // a one-use replay copy
					if used {
						return nil, errors.New("used")
					}
					used = true
					return io.NopCloser(strings.NewReader("payload")), nil
				}
			}},
		}
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", nil)
		req.Header.Set("X-RequestDigest", "provided")
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if fmt.Sprint(received) != "[payload payload]" {
			t.Errorf("unexpected bodies: %q", received)
		}
	})

	t.Run("StreamCanBeExecutedAgain", func(t *testing.T) {
		var received []int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			received = append(received, len(data))
			if len(received) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}))
		defer srv.Close()
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL}}
		src := bytes.NewReader(bytes.Repeat([]byte("s"), int(maxReplayBytes)+1))
		req, _ := http.NewRequest("PUT", srv.URL+"/_api/upload", onlyReader{src})
		req.ContentLength = int64(src.Len())
		req.Header.Set("X-RequestDigest", "provided")
		if resp, err := client.Execute(req); err == nil {
			_ = resp.Body.Close()
			t.Fatal("a stream must not be retried")
		}
		_, _ = src.Seek(0, io.SeekStart)
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if received[1] != int(maxReplayBytes)+1 {
			t.Errorf("unexpected re-executed body: %d", received[1])
		}
	})

	t.Run("NoAuthCnfg", func(t *testing.T) {
		client := &SPClient{}
		req, _ := http.NewRequest("GET", "http://sp/_api/web", nil)
		if _, err := client.Execute(req); err == nil {
			t.Error("expected an error")
		}
	})

	t.Run("NtlmRetriesRejectedRedirect", func(t *testing.T) {
		var attempts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if atomic.AddInt32(&attempts, 1) == 1 {
				http.Redirect(w, r, "/elsewhere", http.StatusFound)
				return
			}
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()

		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: srv.URL, Strategy: "ntlm"}}
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("no redirects") }
		req, _ := http.NewRequest("GET", srv.URL+"/_api/web", nil)
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Errorf("expected 200, got %d", resp.StatusCode)
		}
	})
}

func TestParseRetryAfter(t *testing.T) {
	if d := parseRetryAfter("3"); d != 3*time.Second {
		t.Errorf("seconds: %s", d)
	}
	for _, v := range []string{"", "0", "-5", "junk"} {
		if d := parseRetryAfter(v); d != 0 {
			t.Errorf("%q: %s", v, d)
		}
	}
	date := time.Now().Add(10 * time.Second).UTC().Format(http.TimeFormat)
	if d := parseRetryAfter(date); d <= 5*time.Second || d > 10*time.Second {
		t.Errorf("date: %s", d)
	}
	past := time.Now().Add(-10 * time.Second).UTC().Format(http.TimeFormat)
	if d := parseRetryAfter(past); d != 0 {
		t.Errorf("past date: %s", d)
	}
}

func TestDigestTTL(t *testing.T) {
	cases := map[int]time.Duration{
		1800:        1740 * time.Second,
		120:         60 * time.Second,
		30:          15 * time.Second,
		1:           500 * time.Millisecond,
		0:           time.Minute,
		-10:         time.Minute,
		math.MaxInt: (maxDigestTimeout - 60) * time.Second,
	}
	for timeout, expected := range cases {
		if ttl := digestTTL(timeout); ttl != expected {
			t.Errorf("timeout %d: expected %s, got %s", timeout, expected, ttl)
		}
	}
}

const digestRejection = `{"error":{"code":"-2130575251, Microsoft.SharePoint.SPException","message":{"lang":"en-US","value":"The security validation for this page is invalid."}}}`

func TestIsDigestRejected(t *testing.T) {
	cases := map[string]bool{
		digestRejection: true,
		`{"odata.error":{"code":"-2130575251, Microsoft.SharePoint.SPException","message":{"value":"..."}}}`: true,
		`<?xml version="1.0" encoding="utf-8"?><m:error xmlns:m="http://schemas.microsoft.com/ado/2007/08/dataservices/metadata"><m:code>-2130575251, Microsoft.SharePoint.SPException</m:code><m:message xml:lang="en-US">The security validation for this page is invalid.</m:message></m:error>`: true,
		`<html><body><code>-2130575251</code></body></html>`: false,
		`<m:error xmlns:m="http://schemas.microsoft.com/ado/2007/08/dataservices/metadata"><!-- -2130575251 --><m:code>-2147024891, System.UnauthorizedAccessException</m:code></m:error>`: false,
		`{"error":{"code":"-2147024891, System.UnauthorizedAccessException","message":{"value":"error-2130575251.txt"}}}`:                                                                  false,
		`{"error":{"code":"-2147024891, System.UnauthorizedAccessException","message":{"value":"Security Validation list"}}}`:                                                              false,
		`The security validation for this page is invalid.`:                                                                           false,
		`{"error":{"code":"-2147024891, System.UnauthorizedAccessException","Code":"-2130575251, Microsoft.SharePoint.SPException"}}`: false,
		`<m:error xmlns:m="http://schemas.microsoft.com/ado/2007/08/dataservices/metadata" xmlns:ext="urn:diag"><m:code>-2147024891, System.UnauthorizedAccessException</m:code><ext:code>-2130575251</ext:code></m:error>`: false,
	}
	for body, expected := range cases {
		if isDigestRejected(http.StatusForbidden, body) != expected {
			t.Errorf("%s: expected %v", body, expected)
		}
	}
}

func TestDigestRenewal(t *testing.T) {
	newServer := func(t *testing.T) (*httptest.Server, *int32, *[]string) {
		var digests int32
		var retries []string
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_api/ContextInfo") {
				n := atomic.AddInt32(&digests, 1)
				_, _ = fmt.Fprintf(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D%d","FormDigestTimeoutSeconds":1800}}}`, n)
				return
			}
			mu.Lock()
			retries = append(retries, r.Header.Get("X-Gosip-Retry"))
			mu.Unlock()
			if r.Header.Get("X-RequestDigest") == "D1" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":"-2130575251, Microsoft.SharePoint.SPException","message":{"value":"The security validation for this page is invalid."}}}`))
				return
			}
			_, _ = fmt.Fprint(w, r.Header.Get("X-RequestDigest"))
		}))
		t.Cleanup(srv.Close)
		return srv, &digests, &retries
	}
	uniqueSite := func(srv *httptest.Server) string {
		return srv.URL + fmt.Sprintf("/renewal-%d", time.Now().UnixNano())
	}

	t.Run("Renewed", func(t *testing.T) {
		srv, _, retries := newServer(t)
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}, RetryPolicies: map[int]int{403: 1}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))

		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(data) != "D2" {
			t.Errorf("expected renewed digest, got %q", data)
		}
		if fmt.Sprint(*retries) != "[ 1]" {
			t.Errorf("unexpected attempts: %q", *retries)
		}
	})

	t.Run("NoRetryIsRespected", func(t *testing.T) {
		srv, digests, retries := newServer(t)
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		req.Header.Set("X-Gosip-NoRetry", "true")

		resp, err := client.Execute(req)
		if err == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatal("expected the rejection to be returned")
		}
		_ = resp.Body.Close()
		if len(*retries) != 1 {
			t.Errorf("expected a single request, got %d", len(*retries))
		}

		// The rejected digest is dropped anyway, the next request gets a new one
		req, _ = http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err = client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if atomic.LoadInt32(digests) != 2 {
			t.Errorf("expected the rejected digest to be invalidated")
		}
	})

	t.Run("CallerDigestIsNotRenewed", func(t *testing.T) {
		srv, _, retries := newServer(t)
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		req.Header.Set("X-RequestDigest", "D1")
		resp, err := client.Execute(req)
		if err == nil || resp.StatusCode != http.StatusForbidden {
			t.Error("expected caller provided digest to be rejected")
		}
		_ = resp.Body.Close()
		if len(*retries) != 1 {
			t.Errorf("expected a single request, got %d", len(*retries))
		}
	})

	t.Run("RepeatedRejectionsAreInvalidated", func(t *testing.T) {
		var digests int32
		var mu sync.Mutex
		var sent []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_api/ContextInfo") {
				n := atomic.AddInt32(&digests, 1)
				_, _ = fmt.Fprintf(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D%d","FormDigestTimeoutSeconds":1800}}}`, n)
				return
			}
			d := r.Header.Get("X-RequestDigest")
			mu.Lock()
			sent = append(sent, d)
			mu.Unlock()
			if d == "D1" || d == "D2" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(digestRejection))
				return
			}
			_, _ = fmt.Fprint(w, d)
		}))
		defer srv.Close()
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}

		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err := client.Execute(req)
		if err == nil {
			t.Fatal("expected the second rejection to be returned")
		}
		_ = resp.Body.Close()
		if fmt.Sprint(sent) != "[D1 D2]" {
			t.Errorf("unexpected digests of the first call: %q", sent)
		}

		sent = nil
		req, _ = http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err = client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if fmt.Sprint(sent) != "[D3]" {
			t.Errorf("unexpected digests of the second call: %q", sent)
		}
	})

	t.Run("SameURLRedirectDoesNotRepeat", func(t *testing.T) {
		var posts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_api/ContextInfo") {
				_, _ = fmt.Fprint(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D1","FormDigestTimeoutSeconds":1800}}}`)
				return
			}
			if atomic.AddInt32(&posts, 1) == 1 {
				http.Redirect(w, r, r.URL.Path, http.StatusTemporaryRedirect)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(digestRejection))
		}))
		defer srv.Close()
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err := client.Execute(req)
		if err == nil {
			t.Error("expected an error")
		}
		_ = resp.Body.Close()
		if n := atomic.LoadInt32(&posts); n != 2 {
			t.Errorf("unexpected submissions: %d", n)
		}
	})

	t.Run("SlowRejectionKeepsDetails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_api/ContextInfo") {
				_, _ = fmt.Fprint(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D1","FormDigestTimeoutSeconds":1800}}}`)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("prefix"))
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
			_, _ = w.Write([]byte(" details"))
		}))
		defer srv.Close()
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err := client.Execute(req)
		var spErr *SPError
		if !errors.As(err, &spErr) || spErr.Body != "prefix details" {
			t.Errorf("error details are lost: %v", err)
		}
		_ = resp.Body.Close()
	})

	t.Run("RedirectedRejectionDoesNotRepeat", func(t *testing.T) {
		var posts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/_api/ContextInfo"):
				_, _ = fmt.Fprint(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D1","FormDigestTimeoutSeconds":1800}}}`)
			case r.Method == "POST":
				atomic.AddInt32(&posts, 1)
				http.Redirect(w, r, "/receipt", http.StatusFound)
			default:
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(digestRejection))
			}
		}))
		defer srv.Close()
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}
		client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
			r.Header.Set("X-RequestDigest", "D1")
			return nil
		}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err := client.Execute(req)
		if err == nil {
			t.Error("expected an error")
		}
		_ = resp.Body.Close()
		if n := atomic.LoadInt32(&posts); n != 1 {
			t.Errorf("write is repeated: %d", n)
		}
	})

	t.Run("UnrelatedForbiddenIsNotRenewed", func(t *testing.T) {
		var posts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_api/ContextInfo") {
				_, _ = fmt.Fprint(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D1","FormDigestTimeoutSeconds":1800}}}`)
				return
			}
			atomic.AddInt32(&posts, 1)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"-2147024891, System.UnauthorizedAccessException","message":{"value":"Access denied to list 'Security Validation'."}}}`))
		}))
		defer srv.Close()
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		resp, err := client.Execute(req)
		if err == nil {
			t.Error("expected an error")
		}
		_ = resp.Body.Close()
		if n := atomic.LoadInt32(&posts); n != 1 {
			t.Errorf("write is repeated: %d", n)
		}
	})

	t.Run("RetryPolicyHandlesStalledForbidden", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		var posts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_api/ContextInfo") {
				_, _ = fmt.Fprint(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"D1","FormDigestTimeoutSeconds":1800}}}`)
				return
			}
			if atomic.AddInt32(&posts, 1) == 1 {
				w.WriteHeader(http.StatusForbidden)
				w.(http.Flusher).Flush()
				select { // keep the body open
				case <-release:
				case <-r.Context().Done():
				}
			}
		}))
		defer srv.Close()
		siteURL := uniqueSite(srv)
		client := &SPClient{AuthCnfg: &AnonymousCnfg{SiteURL: siteURL}, RetryPolicies: map[int]int{403: 1}}
		req, _ := http.NewRequest("POST", siteURL+"/_api/post", strings.NewReader("{}"))
		started := time.Now()
		resp, err := client.Execute(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if d := time.Since(started); d > 2*time.Second {
			t.Errorf("retry is delayed by the stalled body: %s", d)
		}
	})

	t.Run("HookDigestIsNotRenewed", func(t *testing.T) {
		srv, _, retries := newServer(t)
		siteURL := uniqueSite(srv)
		client := &SPClient{
			AuthCnfg: &AnonymousCnfg{SiteURL: siteURL},
			Hooks: &HookHandlers{OnRequest: func(e *HookEvent) {
				e.Request.Header.Set("X-RequestDigest", "D1")
			}},
		}
		req, _ := http.NewRequest("GET", siteURL+"/_api/web", nil)
		resp, err := client.Execute(req)
		if err == nil {
			t.Error("expected an error")
		}
		_ = resp.Body.Close()
		if len(*retries) != 1 {
			t.Errorf("expected a single request, got %d", len(*retries))
		}
	})
}
