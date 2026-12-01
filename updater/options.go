package updater

import (
	"net/http"
	"time"

	"github.com/cruffinoni/goreleasekit/release"
)

// Default limits applied unless overridden by options.
const (
	DefaultTimeout        = 10 * time.Minute
	DefaultMaxArchiveSize = 256 << 20
	DefaultMaxBinarySize  = 512 << 20
	maxChecksumsSize      = 1 << 20
	maxArchiveEntries     = 10_000
)

type config struct {
	httpClient     *http.Client
	baseURL        string
	platform       release.Platform
	executable     string
	progress       ProgressFunc
	timeout        time.Duration
	maxArchiveSize int64
	maxBinarySize  int64
}

// Option configures an Updater.
type Option func(*config)

// WithHTTPClient sets the HTTP client used for release lookups and
// downloads. The client is not modified. Use it to inject proxies,
// transports or test servers.
func WithHTTPClient(c *http.Client) Option {
	return func(cfg *config) { cfg.httpClient = c }
}

// WithBaseURL replaces https://github.com, for example with a test server or
// a mirror exposing the same URL layout. It must be an absolute http or https
// URL; New validates it.
func WithBaseURL(u string) Option {
	return func(cfg *config) { cfg.baseURL = u }
}

// WithPlatform selects the release platform instead of the running one. It
// controls which archive is downloaded, not how the file is replaced.
func WithPlatform(p release.Platform) Option {
	return func(cfg *config) { cfg.platform = p }
}

// WithExecutable sets the file to replace instead of the running executable.
func WithExecutable(path string) Option {
	return func(cfg *config) { cfg.executable = path }
}

// WithProgress registers a progress callback.
func WithProgress(fn ProgressFunc) Option {
	return func(cfg *config) { cfg.progress = fn }
}

// WithTimeout bounds a whole Check or Update call. The default is
// DefaultTimeout; a non-positive value is rejected by New.
func WithTimeout(d time.Duration) Option {
	return func(cfg *config) { cfg.timeout = d }
}

// WithMaxArchiveSize bounds the downloaded archive size in bytes.
func WithMaxArchiveSize(n int64) Option {
	return func(cfg *config) { cfg.maxArchiveSize = n }
}

// WithMaxBinarySize bounds the extracted executable size in bytes.
func WithMaxBinarySize(n int64) Option {
	return func(cfg *config) { cfg.maxBinarySize = n }
}
