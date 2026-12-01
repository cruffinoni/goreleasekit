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

// Fetch streams the body of a GET request for url into w. It fails when the
// status is not 200, when the body is larger than opts.Limit and when ctx is
// cancelled. It returns the number of bytes written.
func Fetch(ctx context.Context, client *http.Client, url string, w io.Writer, opts Options) (int64, error) {
	if opts.Limit <= 0 {
		return 0, fmt.Errorf("download %s: size limit must be positive", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("download %s: build request: %w", url, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return 0, fmt.Errorf("download %s: %w", url, ErrNotFound)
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
