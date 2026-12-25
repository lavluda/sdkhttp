# sdkhttp

[![CI](https://github.com/lavluda/sdkhttp/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/lavluda/sdkhttp/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/lavluda/sdkhttp.svg)](https://pkg.go.dev/github.com/lavluda/sdkhttp)
[![Version](https://img.shields.io/github/v/tag/lavluda/sdkhttp?label=version&sort=semver)](https://github.com/lavluda/sdkhttp/tags)
[![Go version](https://img.shields.io/github/go-mod/go-version/lavluda/sdkhttp)](https://github.com/lavluda/sdkhttp/blob/main/go.mod)
[![License](https://img.shields.io/github/license/lavluda/sdkhttp)](https://github.com/lavluda/sdkhttp/blob/main/LICENSE)
[![Open issues](https://img.shields.io/github/issues/lavluda/sdkhttp)](https://github.com/lavluda/sdkhttp/issues)

**Trace, log and fake the requests of third-party SDKs in go.laravel.com.**

[Install](#install) · [Quick start](#quick-start) · [Limits](#limits) · [License](#license)

Connects third-party SDKs to the HTTP client of a [go.laravel.com](https://go.laravel.com)
application. The requests of the SDK are then traced and logged, and tests can fake them
with `go.laravel.com/httpclienttest`.

## Install

```sh
go get github.com/lavluda/sdkhttp
```

Requires Go 1.27 or later.

## Quick start

```go
// An SDK that takes a context for each request:
api := payments.New(key, payments.WithHTTPClient(sdkhttp.Client(30*time.Second, "payments.example.com")))

// An SDK that takes no context: make a client for each call.
sms := texting.New(key, sdkhttp.Bound(ctx, 30*time.Second))
```

In a test, a fake answers the SDK:

```go
client := laraveltest.New(t, bootstrap.Options())
httpclienttest.New(client).Respond("https://payments.example.com/*", httpclienttest.JSON(customer))
```

The host names after the timeout are hosts that a test must never contact. In a test
binary, a request to one of them or to a subdomain fails with `sdkhttp.ErrBlocked`,
unless a fake answers it. `sdkhttp.Guard` adds the same check to a client that a caller
supplies. Outside a test binary, the names have no effect.

## Limits

- A request whose context carries no application is sent directly: it is not traced and
  a fake cannot answer it.
- The body of a request is read into memory. The body of a response is streamed.
- `Bound` does not follow redirects.

## Contributing

Bug reports and pull requests are welcome. For a large change, please
[open an issue](https://github.com/lavluda/sdkhttp/issues) first. Run `go test ./...` before you send a pull request.

## License

[MIT](https://github.com/lavluda/sdkhttp/blob/main/LICENSE)
