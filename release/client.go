package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/cruffinoni/goreleasekit/semver"
)

// DefaultBaseURL is the GitHub web endpoint used to resolve releases and
// download assets.
const DefaultBaseURL = "https://github.com"

const (
	maxRedirects    = 5
	maxDrainedBytes = 64 << 10
)

// ErrNoRelease is returned when a repository has no published stable
// release.
var ErrNoRelease = errors.New("no published release")

// ErrInvalidRepository is returned when a repository reference is not of the
// form OWNER/NAME.
var ErrInvalidRepository = errors.New("invalid repository")

var repoPartRegexp = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Repository identifies a GitHub repository.
type Repository struct {
	Owner string
	Name  string
}

// ParseRepository parses an OWNER/NAME reference such as
// "cruffinoni/goreleasekit".
func ParseRepository(s string) (Repository, error) {
	owner, name, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok || !repoPartRegexp.MatchString(owner) || !repoPartRegexp.MatchString(name) ||
		owner == "." || owner == ".." || name == "." || name == ".." {
		return Repository{}, fmt.Errorf("%w %q: expected OWNER/NAME", ErrInvalidRepository, s)
	}
	return Repository{Owner: owner, Name: name}, nil
}

// String formats r as OWNER/NAME.
func (r Repository) String() string {
	return r.Owner + "/" + r.Name
}

// Release identifies a published release by its tag and parsed version.
type Release struct {
	Tag     string
	Version semver.Version
}

// ForVersion returns the release published for v under the vX.Y.Z tag
// convention.
func ForVersion(v semver.Version) Release {
	return Release{Tag: v.Tag(), Version: v}
}

// Client resolves releases and asset URLs of one repository. By default it
// talks to the GitHub web endpoints rather than the REST API, so it needs no
// authentication and is not subject to API rate limits. Private repositories
// are not reachable that way: use WithAPI to switch to the authenticated
// REST API.
type Client struct {
	repo    Repository
	baseURL *url.URL
	http    *http.Client
	api     *apiConfig
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithHTTPClient sets the HTTP client used for every request. The client is
// never modified; redirects are inspected through a shallow copy.
func WithHTTPClient(c *http.Client) ClientOption {
	return func(cl *Client) { cl.http = c }
}

// WithBaseURL replaces DefaultBaseURL, for example with a test server or a
// mirror exposing the same URL layout.
func WithBaseURL(u *url.URL) ClientOption {
	return func(cl *Client) { cl.baseURL = u }
}

// ParseBaseURL validates an absolute http or https URL for WithBaseURL.
func ParseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse base URL %q: %w", raw, err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("base URL %q must be an absolute http or https URL", raw)
	}
	return u, nil
}

// NewClient returns a Client for repo. Without options it uses
// DefaultBaseURL and http.DefaultClient.
func NewClient(repo Repository, opts ...ClientOption) *Client {
	c := &Client{
		repo:    repo,
		baseURL: &url.URL{Scheme: "https", Host: "github.com"},
		http:    http.DefaultClient,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *Client) repoURL(elem ...string) string {
	return c.baseURL.JoinPath(append([]string{c.repo.Owner, c.repo.Name}, elem...)...).String()
}

// AssetURL returns the web download URL of the named asset of rel. It does
// not apply to clients configured with WithAPI: use AssetRequest.
func (c *Client) AssetURL(rel Release, asset string) string {
	return c.repoURL("releases", "download", rel.Tag, asset)
}

// AssetRequest returns a GET request that downloads the named asset of rel.
// For web clients it targets AssetURL. With WithAPI, it looks the asset up in
// the release and returns an authenticated request for its content; that
// request redirects to a storage host, which must not receive the token. It
// returns an error wrapping ErrAssetNotFound when the release or the asset
// does not exist, and ErrUnauthorized when the API denies access.
func (c *Client) AssetRequest(ctx context.Context, rel Release, asset string) (*http.Request, error) {
	if c.api != nil {
		return c.assetRequestFromAPI(ctx, rel, asset)
	}
	target := c.AssetURL(rel, asset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build request for %s: %w", target, err)
	}
	return req, nil
}

func (c *Client) resolveRedirect(ctx context.Context, client *http.Client, target string) (*url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", target, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainedBytes))

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w for %s: repository not found or without releases", ErrNoRelease, c.repo)
	case resp.StatusCode < 300 || resp.StatusCode > 399:
		return nil, fmt.Errorf("resolve latest release of %s: unexpected HTTP status %s", c.repo, resp.Status)
	}
	loc, err := resp.Location()
	if err != nil {
		return nil, fmt.Errorf("resolve latest release of %s: redirect without location: %w", c.repo, err)
	}
	return loc, nil
}

func (c *Client) releaseFromLocation(loc *url.URL) (Release, bool, error) {
	segments := strings.Split(strings.Trim(loc.EscapedPath(), "/"), "/")
	n := len(segments)
	switch {
	case n >= 2 && segments[n-2] == "releases" && segments[n-1] == "latest":
		return Release{}, false, nil
	case n >= 1 && segments[n-1] == "releases":
		return Release{}, false, fmt.Errorf("%w for %s", ErrNoRelease, c.repo)
	case n < 3 || segments[n-3] != "releases" || segments[n-2] != "tag":
		return Release{}, false, fmt.Errorf("resolve latest release of %s: unexpected redirect to %s", c.repo, loc.Redacted())
	}
	tag, err := url.PathUnescape(segments[n-1])
	if err != nil {
		return Release{}, false, fmt.Errorf("resolve latest release of %s: decode tag: %w", c.repo, err)
	}
	v, err := semver.ParseTag(tag)
	if err != nil {
		return Release{}, false, fmt.Errorf("resolve latest release of %s: %w", c.repo, err)
	}
	return Release{Tag: tag, Version: v}, true, nil
}

// Latest resolves the release GitHub marks as latest. Web clients follow the
// /releases/latest redirect without downloading release pages: renamed
// repositories are followed for a bounded number of hops, and redirects that
// leave the base URL's scheme and host are rejected. Clients configured with
// WithAPI read GET /repos/{owner}/{repo}/releases/latest. It returns an error
// wrapping ErrNoRelease when the repository has no latest release, and
// ErrUnauthorized when the API denies access.
func (c *Client) Latest(ctx context.Context) (Release, error) {
	if c.api != nil {
		return c.latestFromAPI(ctx)
	}
	noFollow := *c.http
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	target, err := url.Parse(c.repoURL("releases", "latest"))
	if err != nil {
		return Release{}, fmt.Errorf("build latest release URL: %w", err)
	}
	for range maxRedirects {
		loc, err := c.resolveRedirect(ctx, &noFollow, target.String())
		if err != nil {
			return Release{}, err
		}
		target = target.ResolveReference(loc)
		if target.Scheme != c.baseURL.Scheme || target.Host != c.baseURL.Host {
			return Release{}, fmt.Errorf("resolve latest release of %s: redirect to unexpected host %s", c.repo, target.Redacted())
		}
		rel, found, err := c.releaseFromLocation(target)
		if err != nil || found {
			return rel, err
		}
	}
	return Release{}, fmt.Errorf("resolve latest release of %s: more than %d redirects", c.repo, maxRedirects)
}
