// Package download fetches HTTP resources with a size bound, context
// cancellation and progress reporting.
package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ErrTooLarge is returned when a response exceeds the configured limit.
var ErrTooLarge = errors.New("download exceeds size limit")

// ErrNotFound is returned when the server answers 404 Not Found.
var ErrNotFound = errors.New("resource not found")

// ErrUnauthorized is returned when the server answers 401 Unauthorized or
// 403 Forbidden.
var ErrUnauthorized = errors.New("access denied")

// Options bounds and observes a download.
type Options struct {
	// Limit is the maximum number of bytes accepted. It must be positive.
	Limit int64
	// Progress, when set, is called after every chunk with the number of
	// bytes received so far and the expected total, or -1 when unknown.
	Progress func(done, total int64)
}

type progressWriter struct {
	done     int64
	total    int64
	progress func(done, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.progress != nil {
		p.progress(p.done, p.total)
	}
	return len(b), nil
}

// withoutCrossHostAuthorization returns a shallow copy of client that drops
// the Authorization header whenever a redirect leaves the original scheme
// and host, so a token never reaches the storage host serving the asset.
// The original redirect policy, or the default limit, still applies.
func withoutCrossHostAuthorization(client *http.Client) *http.Client {
	c := *client
	next := client.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
			req.Header.Del("Authorization")
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}

// FetchRequest sends req, which must be a GET request, and streams the
// response body into w. It fails when the status is not 200, when the body is
// larger than opts.Limit and when the request context is cancelled. Redirects
// to another host do not carry req's Authorization header. It returns the
// number of bytes written.
func FetchRequest(client *http.Client, req *http.Request, w io.Writer, opts Options) (int64, error) {
	url := req.URL.Redacted()
	if opts.Limit <= 0 {
		return 0, fmt.Errorf("download %s: size limit must be positive", url)
	}
	resp, err := withoutCrossHostAuthorization(client).Do(req)
	if err != nil {
		return 0, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return 0, fmt.Errorf("download %s: %w", url, ErrNotFound)
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return 0, fmt.Errorf("download %s: %w: HTTP status %s", url, ErrUnauthorized, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("download %s: unexpected HTTP status %s", url, resp.Status)
	case resp.ContentLength > opts.Limit:
		return 0, fmt.Errorf("download %s: %w: %d bytes announced, limit is %d", url, ErrTooLarge, resp.ContentLength, opts.Limit)
	}

	pw := &progressWriter{total: resp.ContentLength, progress: opts.Progress}
	n, err := io.Copy(io.MultiWriter(w, pw), io.LimitReader(resp.Body, opts.Limit+1))
	if err != nil {
		return n, fmt.Errorf("download %s: %w", url, err)
	}
	if n > opts.Limit {
		return n, fmt.Errorf("download %s: %w of %d bytes", url, ErrTooLarge, opts.Limit)
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return n, fmt.Errorf("download %s: truncated body: got %d of %d bytes", url, n, resp.ContentLength)
	}
	return n, nil
}

// Fetch streams the body of a GET request for url into w. See FetchRequest.
func Fetch(ctx context.Context, client *http.Client, url string, w io.Writer, opts Options) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("download %s: build request: %w", url, err)
	}
	return FetchRequest(client, req, w, opts)
}
