package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cruffinoni/goreleasekit/semver"
)

// ErrUnauthorized is returned when the GitHub REST API rejects the request
// with 401 Unauthorized or 403 Forbidden, typically because the token is
// missing, expired or lacks access to the repository.
var ErrUnauthorized = errors.New("access to the release denied")

// ErrAssetNotFound is returned when a release, or the named asset in it,
// does not exist.
var ErrAssetNotFound = errors.New("release asset not found")

const (
	apiVersion      = "2022-11-28"
	maxAPIBodyBytes = 8 << 20
)

// WithAPI switches the client to the GitHub REST API rooted at apiBase, for
// example https://api.github.com, https://api.SUBDOMAIN.ghe.com or
// https://HOST/api/v3 on GitHub Enterprise Server. Requests carry the token
// returned by token, so private repositories work. The base URL set with
// WithBaseURL is then unused. Use ParseBaseURL to validate apiBase.
func WithAPI(apiBase *url.URL, token TokenFunc) ClientOption {
	return func(cl *Client) { cl.api = &apiConfig{base: apiBase, token: token} }
}

// TokenFunc returns the token sent as a bearer token to the GitHub REST API.
// It is called before every API request, so it may resolve the token lazily;
// cache the value if resolving it is expensive. An empty token sends
// unauthenticated requests.
type TokenFunc func(ctx context.Context) (string, error)

type apiConfig struct {
	base  *url.URL
	token TokenFunc
}

// apiRelease is the subset of the GitHub REST API release object the client
// reads.
type apiRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"assets"`
}

func (c *Client) apiURL(elem ...string) string {
	return c.api.base.JoinPath(append([]string{"repos", c.repo.Owner, c.repo.Name}, elem...)...).String()
}

// newAPIRequest builds an authenticated GET request for the API endpoint.
func (c *Client) newAPIRequest(ctx context.Context, target, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	token := ""
	if c.api.token != nil {
		if token, err = c.api.token(ctx); err != nil {
			return nil, fmt.Errorf("%w: resolve token: %w", ErrUnauthorized, err)
		}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// getRelease fetches one release object. notFound is wrapped when the API
// answers 404.
func (c *Client) getRelease(ctx context.Context, notFound error, elem ...string) (apiRelease, error) {
	target := c.apiURL(elem...)
	req, err := c.newAPIRequest(ctx, target, "application/vnd.github+json")
	if err != nil {
		return apiRelease{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return apiRelease{}, fmt.Errorf("request %s: %w", target, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return apiRelease{}, fmt.Errorf("%w for %s: HTTP status %s", notFound, c.repo, resp.Status)
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return apiRelease{}, fmt.Errorf("%w for %s: HTTP status %s", ErrUnauthorized, c.repo, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return apiRelease{}, fmt.Errorf("request %s: unexpected HTTP status %s", target, resp.Status)
	}
	var rel apiRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBodyBytes)).Decode(&rel); err != nil {
		return apiRelease{}, fmt.Errorf("decode release of %s: %w", c.repo, err)
	}
	return rel, nil
}

// latestFromAPI resolves the release GitHub marks as latest through
// GET /repos/{owner}/{repo}/releases/latest.
func (c *Client) latestFromAPI(ctx context.Context) (Release, error) {
	rel, err := c.getRelease(ctx, ErrNoRelease, "releases", "latest")
	if err != nil {
		return Release{}, fmt.Errorf("resolve latest release of %s: %w", c.repo, err)
	}
	v, err := semver.ParseTag(rel.TagName)
	if err != nil {
		return Release{}, fmt.Errorf("resolve latest release of %s: %w", c.repo, err)
	}
	return Release{Tag: rel.TagName, Version: v}, nil
}

// assetRequestFromAPI looks the asset up in the release at rel.Tag and
// returns an authenticated request for its binary content.
func (c *Client) assetRequestFromAPI(ctx context.Context, rel Release, asset string) (*http.Request, error) {
	r, err := c.getRelease(ctx, ErrAssetNotFound, "releases", "tags", rel.Tag)
	if err != nil {
		return nil, fmt.Errorf("look up %s in %s: %w", asset, rel.Tag, err)
	}
	for _, a := range r.Assets {
		if a.Name == asset {
			return c.newAPIRequest(ctx, c.apiURL("releases", "assets", strconv.FormatInt(a.ID, 10)), "application/octet-stream")
		}
	}
	return nil, fmt.Errorf("%w: %s has no asset %s", ErrAssetNotFound, rel.Tag, asset)
}
