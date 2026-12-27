// Package sdkhttp connects third-party SDKs to the HTTP client of a
// go.laravel.com application. The requests of the SDK are then traced and logged,
// and a test can fake them with go.laravel.com/httpclienttest.
//
// A client can also refuse hosts that a test must never contact, such as the
// live API of a payment provider.
package sdkhttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/httpclient"
)

// ErrBlocked is what a test gets for a request to a blocked host that nothing
// fakes.
var ErrBlocked = errors.New("sdkhttp: a test must not contact this host: fake the request with go.laravel.com/httpclienttest and pass the application's context")

// Client returns an HTTP client for an SDK that passes a context to each
// request. A request goes through the application whose context it carries. A
// request without such a context is sent directly and cannot be faked.
//
// The timeout covers the whole request with its body, zero means no limit. In a
// test binary, a request to one of the blocked hosts or to a subdomain of it
// fails with ErrBlocked, unless a fake answers it.
func Client(timeout time.Duration, blocked ...string) *http.Client {
	return &http.Client{Transport: transport{blocked: blocked}, Timeout: timeout}
}

// Bound is Client for an SDK that takes no context: each request uses ctx, and
// ends when ctx ends. It does not follow redirects. Make one for each call and do
// not keep it longer than ctx.
func Bound(ctx context.Context, timeout time.Duration, blocked ...string) *http.Client {
	return &http.Client{
		Transport:     bound{ctx, transport{blocked: blocked}},
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Guard adds the blocked hosts of Client to a client that a caller supplies. It
// changes nothing outside a test binary, or when the client has a transport of
// its own, because that can be a stub. A nil client is http.DefaultClient.
func Guard(client *http.Client, blocked ...string) *http.Client {
	if !testing.Testing() || (client != nil && client.Transport != nil && client.Transport != http.DefaultTransport) {
		return client
	}
	guarded := http.Client{}
	if client != nil {
		guarded = *client
	}
	guarded.Transport = direct{blocked}
	return &guarded
}

type transport struct{ blocked []string }

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !scoped(req.Context()) {
		return direct{t.blocked}.RoundTrip(req)
	}

	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		// As net/http does, so that a body that was cut off is not sent as a whole one.
		if req.ContentLength > 0 && req.ContentLength != int64(len(body)) {
			return nil, fmt.Errorf("sdkhttp: ContentLength=%d with a body of %d bytes", req.ContentLength, len(body))
		}
	}

	// The http.Client around this transport handles the timeout and redirects.
	client := httpclient.Timeout(0).
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }).
		BeforeSending(func(out *http.Request) error {
			for name, values := range req.Header {
				out.Header[name] = slices.Clone(values)
			}
			if _, ok := req.Header["Content-Type"]; !ok {
				out.Header.Del("Content-Type")
			}
			out.Host = req.Host
			return nil
		})
	// A fake answers before the transport, so only a real request is refused.
	if isBlocked(req.URL.Hostname(), t.blocked) {
		client = client.Transport(direct{t.blocked})
	}
	if req.Body != nil && req.Body != http.NoBody {
		client = client.Body(body, req.Header.Get("Content-Type"))
	}
	res, err := client.Stream(req.Context(), req.Method, req.URL.String())
	// A ConnectionError hides that a deadline is a timeout, which an SDK reads from net.Error.
	var failed *httpclient.ConnectionError
	if req.Context().Err() != nil && errors.As(err, &failed) {
		return nil, failed.Err
	}
	return res, err
}

type bound struct {
	ctx  context.Context
	next transport
}

func (b bound) RoundTrip(req *http.Request) (*http.Response, error) {
	// The context of the request holds the timeout of the http.Client. Its deadline is
	// copied, because a cancel would report a timeout as context.Canceled.
	deadline, timed := req.Context().Deadline()
	ctx, cancel := context.WithCancel(b.ctx)
	if timed {
		cancel()
		ctx, cancel = context.WithDeadline(b.ctx, deadline)
	}
	stop := context.AfterFunc(req.Context(), func() {
		if !timed || !errors.Is(req.Context().Err(), context.DeadlineExceeded) {
			cancel()
		}
	})
	done := func() {
		stop()
		cancel()
	}
	res, err := b.next.RoundTrip(req.WithContext(ctx))
	if err != nil {
		done()
		return nil, err
	}
	res.Body = &boundBody{res.Body, done}
	return res, nil
}

// boundBody keeps the context alive until the SDK has read the response.
type boundBody struct {
	io.ReadCloser
	done func()
}

func (b *boundBody) Close() error {
	defer b.done()
	return b.ReadCloser.Close()
}

// direct sends a request with the default transport, except to a blocked host.
type direct struct{ blocked []string }

func (d direct) RoundTrip(req *http.Request) (*http.Response, error) {
	if host := req.URL.Hostname(); isBlocked(host, d.blocked) {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("%w (%s)", ErrBlocked, host)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func isBlocked(host string, blocked []string) bool {
	if !testing.Testing() {
		return false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return slices.ContainsFunc(blocked, func(name string) bool {
		name = strings.ToLower(name)
		return host == name || strings.HasSuffix(host, "."+name)
	})
}

// scoped reports whether ctx carries an application. The framework only offers
// accessors that panic without one.
func scoped(ctx context.Context) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return config.From(ctx) != nil
}
