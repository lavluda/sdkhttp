package sdkhttp_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	"github.com/lavluda/sdkhttp"
)

func newApp(t *testing.T) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{})
}

func send(t *testing.T, client *http.Client, ctx context.Context, method, url, body string) (*http.Response, string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Test", "yes")
	res, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	return res, string(text), err
}

func TestRequestsCanBeFaked(t *testing.T) {
	app := newApp(t)
	fake := httpclienttest.New(app).Respond("https://api.example.com/*", httpclienttest.Text("faked"))

	for name, c := range map[string]struct {
		client *http.Client
		ctx    context.Context
	}{
		"client": {sdkhttp.Client(time.Second, "example.com"), app.Context()},
		"bound":  {sdkhttp.Bound(app.Context(), time.Second, "example.com"), context.Background()},
	} {
		if _, body, err := send(t, c.client, c.ctx, "POST", "https://api.example.com/v1", "data"); err != nil || body != "faked" {
			t.Errorf("%s: %q, %v", name, body, err)
		}
	}
	fake.AssertSentCount(2)
	fake.AssertSent(func(req *httpclienttest.Request) bool {
		return req.Method == "POST" && string(req.Body) == "data" && req.Header.Get("X-Test") == "yes"
	})
}

func TestBlockedHosts(t *testing.T) {
	app := newApp(t)
	for name, c := range map[string]struct {
		client *http.Client
		ctx    context.Context
	}{
		"application context": {sdkhttp.Client(0, "example.com"), app.Context()},
		"other context":       {sdkhttp.Client(0, "example.com"), context.Background()},
		"bound":               {sdkhttp.Bound(app.Context(), 0, "Example.com"), context.Background()},
		"guarded":             {sdkhttp.Guard(&http.Client{}, "example.com"), context.Background()},
		"guarded nil":         {sdkhttp.Guard(nil, "example.com"), context.Background()},
	} {
		for _, url := range []string{"https://example.com/", "https://API.example.com./v1"} {
			if _, _, err := send(t, c.client, c.ctx, "POST", url, "data"); !errors.Is(err, sdkhttp.ErrBlocked) {
				t.Errorf("%s %s: %v", name, url, err)
			}
		}
	}
}

func TestOtherHostsAreReached(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, r.Method+" "+r.Header.Get("X-Test")+" "+string(body))
	}))
	defer server.Close()
	app := newApp(t)
	for name, c := range map[string]struct {
		client *http.Client
		ctx    context.Context
	}{
		"application context": {sdkhttp.Client(time.Minute, "example.com"), app.Context()},
		"other context":       {sdkhttp.Client(time.Minute, "example.com"), context.Background()},
		"bound":               {sdkhttp.Bound(app.Context(), time.Minute, "example.com"), context.Background()},
		"guarded":             {sdkhttp.Guard(nil, "example.com"), context.Background()},
	} {
		if _, body, err := send(t, c.client, c.ctx, "PUT", server.URL, "data"); err != nil || body != "PUT yes data" {
			t.Errorf("%s: %q, %v", name, body, err)
		}
	}
}

func TestRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/next", http.StatusFound)
		}
	}))
	defer server.Close()
	app := newApp(t)
	if res, _, err := send(t, sdkhttp.Client(0), app.Context(), "GET", server.URL, ""); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("client: %v, %v", res, err)
	}
	if res, _, err := send(t, sdkhttp.Bound(app.Context(), 0), context.Background(), "GET", server.URL, ""); err != nil || res.StatusCode != http.StatusFound {
		t.Errorf("bound: %v, %v", res, err)
	}
}

// The server sends its headers for /body and nothing for another path.
func TestTimeoutAndCancel(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/body" {
			w.(http.Flusher).Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	app := newApp(t)

	for _, path := range []string{"/headers", "/body"} {
		const limit = 50 * time.Millisecond
		if _, _, err := send(t, sdkhttp.Client(limit), app.Context(), "GET", server.URL+path, ""); err == nil {
			t.Errorf("client %s: no timeout", path)
		}
		if _, _, err := send(t, sdkhttp.Bound(app.Context(), limit), context.Background(), "GET", server.URL+path, ""); err == nil {
			t.Errorf("bound %s: no timeout", path)
		}
		ctx, cancel := context.WithTimeout(app.Context(), limit)
		if _, _, err := send(t, sdkhttp.Bound(ctx, 0), context.Background(), "GET", server.URL+path, ""); err == nil {
			t.Errorf("bound %s: the end of ctx did not stop the request", path)
		}
		cancel()
	}
}

// An SDK tells a timeout, which it can retry, from the cancel of its caller.
func TestTimeoutIsNotACancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/body" {
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	app := newApp(t)
	const limit = 10 * time.Millisecond

	for name, clients := range map[string]struct{ limited, open *http.Client }{
		"client": {sdkhttp.Client(limit), sdkhttp.Client(0)},
		"bound":  {sdkhttp.Bound(app.Context(), limit), sdkhttp.Bound(app.Context(), 0)},
	} {
		for _, path := range []string{"/headers", "/body"} {
			check := func(kind string, err error) {
				t.Helper()
				var timeout net.Error
				if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || !errors.As(err, &timeout) || !timeout.Timeout() {
					t.Errorf("%s %s, %s: %v is not a timeout", name, path, kind, err)
				}
			}
			// The two timers of the deadline race, so one request proves little.
			for range 20 {
				_, _, err := send(t, clients.limited, app.Context(), "GET", server.URL+path, "")
				check("timeout of the client", err)
			}
			ctx, cancel := context.WithTimeout(app.Context(), limit)
			_, _, err := send(t, clients.open, ctx, "GET", server.URL+path, "")
			check("deadline of the request", err)
			cancel()

			ctx, cancel = context.WithCancel(app.Context())
			time.AfterFunc(limit, cancel)
			if _, _, err := send(t, clients.open, ctx, "GET", server.URL+path, ""); !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s %s: %v is not a cancel", name, path, err)
			}
		}
	}
}

func TestABodyThatIsCutOffIsNotSent(t *testing.T) {
	app := newApp(t)
	fake := httpclienttest.New(app).Respond("*", httpclienttest.Text("faked"))
	req, err := http.NewRequestWithContext(app.Context(), "PUT", "https://api.example.com/", io.NopCloser(strings.NewReader("abc")))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 10
	if _, err := sdkhttp.Client(0).Do(req); err == nil {
		t.Error("no error")
	}
	fake.AssertSentCount(0)
}

func TestGuardKeepsAStub(t *testing.T) {
	stub := &http.Client{Transport: &http.Transport{}}
	if sdkhttp.Guard(stub, "example.com") != stub {
		t.Error("a client with its own transport was replaced")
	}
	if got := sdkhttp.Guard(&http.Client{Timeout: time.Second}, "example.com"); got.Timeout != time.Second {
		t.Errorf("timeout: %v", got.Timeout)
	}
}
