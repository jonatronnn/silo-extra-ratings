// Package trakt reads a title's community rating straight from the Trakt API.
//
// MDBList also carries Trakt ratings, but Trakt has blocked MDBList's API
// access, so its copy is frozen and missing for newer titles. With a Trakt
// client ID configured the plugin asks Trakt itself and prefers that answer.
package trakt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"silo-plugin-extra-ratings/metadata"
)

const (
	defaultBaseURL = "https://api.trakt.tv"
	maxBody        = 256 << 10

	// Trakt allows 1000 GET calls per 5 minutes per app; stay well under it.
	requestsPerSecond = 3
	requestBurst      = 6

	// maxWait bounds how long one lookup queues for the rate limiter. Silo's
	// bulk enrichment runs up to 100 lookups at once against a 30s deadline;
	// a lookup that would wait longer gives up on Trakt and keeps MDBList's
	// copy instead of failing the whole title.
	maxWait = 15 * time.Second
)

// ErrNotConfigured means no client ID is set.
var ErrNotConfigured = errors.New("trakt: no client ID configured")

// Client fetches Trakt ratings.
type Client struct {
	httpClient *http.Client
	limiter    *rate.Limiter

	mu        sync.RWMutex
	clientID  string
	baseURL   string
	userAgent string
	pausedTil time.Time
}

// NewClient builds an unconfigured client.
func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{Timeout: 15 * time.Second},
		limiter:    rate.NewLimiter(rate.Limit(requestsPerSecond), requestBurst),
		baseURL:    defaultBaseURL,
		userAgent:  "silo-plugin-extra-ratings",
	}
}

// SetClientID sets the Trakt app's client ID ("" turns Trakt lookups off).
func (c *Client) SetClientID(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clientID = strings.TrimSpace(id)
}

// SetBaseURL points the client at another host (tests).
func (c *Client) SetBaseURL(u string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.baseURL = strings.TrimRight(u, "/")
}

// SetUserAgent sets the User-Agent Trakt requires on every call.
func (c *Client) SetUserAgent(ua string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.userAgent = ua
}

// Configured reports whether a client ID is set.
func (c *Client) Configured() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.clientID != ""
}

// Rating looks up one title. It returns (nil, nil) when Trakt does not know
// the title or has no votes for it, and an error when Trakt could not answer.
func (c *Client) Rating(ctx context.Context, req metadata.MetadataRequest) (*metadata.RatingSource, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	kind, ok := traktType(req.ContentType)
	if !ok {
		return nil, nil
	}

	id, err := c.resolveID(ctx, kind, req.ProviderIDs)
	if err != nil || id == "" {
		return nil, err
	}

	var body struct {
		Rating float64 `json:"rating"`
		Votes  int64   `json:"votes"`
	}
	found, err := c.get(ctx, "/"+kind+"s/"+url.PathEscape(id)+"/ratings", &body)
	if err != nil || !found {
		return nil, err
	}
	if body.Votes <= 0 || body.Rating <= 0 || body.Rating > 10 {
		return nil, nil
	}
	return &metadata.RatingSource{Score: math.Round(body.Rating*100) / 10, Votes: body.Votes}, nil
}

// resolveID returns an ID the ratings route accepts. Trakt takes an IMDb ID
// directly; a TMDB or TVDB ID needs one search call to find the Trakt ID.
func (c *Client) resolveID(ctx context.Context, kind string, ids map[string]string) (string, error) {
	if imdb := strings.ToLower(strings.TrimSpace(ids["imdb"])); strings.HasPrefix(imdb, "tt") && len(imdb) > 2 {
		return imdb, nil
	}
	for _, key := range []string{"tmdb", "tvdb"} {
		raw := strings.TrimSpace(ids[key])
		if n, err := strconv.ParseUint(raw, 10, 64); err != nil || n == 0 {
			continue
		}
		var hits []map[string]json.RawMessage
		found, err := c.get(ctx, "/search/"+key+"/"+raw+"?type="+kind, &hits)
		if err != nil {
			return "", err
		}
		if !found {
			continue
		}
		for _, hit := range hits {
			var entry struct {
				IDs struct {
					Trakt int64 `json:"trakt"`
				} `json:"ids"`
			}
			if raw, ok := hit[kind]; ok && json.Unmarshal(raw, &entry) == nil && entry.IDs.Trakt > 0 {
				return strconv.FormatInt(entry.IDs.Trakt, 10), nil
			}
		}
	}
	return "", nil
}

// get performs one GET and decodes a 200 into out. A 404 is (false, nil).
func (c *Client) get(ctx context.Context, path string, out any) (bool, error) {
	c.mu.RLock()
	clientID, baseURL, ua, paused := c.clientID, c.baseURL, c.userAgent, c.pausedTil
	c.mu.RUnlock()

	if time.Now().Before(paused) {
		return false, fmt.Errorf("trakt: rate limited until %s", paused.Format(time.RFC3339))
	}
	waitCtx, cancel := context.WithTimeout(ctx, maxWait)
	err := c.limiter.Wait(waitCtx)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, fmt.Errorf("trakt: busy, skipped: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("trakt-api-version", "2")
	req.Header.Set("trakt-api-key", clientID)
	req.Header.Set("User-Agent", ua)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("trakt: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return false, fmt.Errorf("trakt: read body: %w", err)
	}

	switch {
	case resp.StatusCode == http.StatusOK:
		if err := json.Unmarshal(data, out); err != nil {
			return false, fmt.Errorf("trakt: decode %s: %w", path, err)
		}
		return true, nil
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		wait := 60 * time.Second
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s < 3600 {
			wait = time.Duration(s) * time.Second
		}
		c.mu.Lock()
		c.pausedTil = time.Now().Add(wait)
		c.mu.Unlock()
		return false, fmt.Errorf("trakt: rate limited for %s", wait)
	default:
		return false, fmt.Errorf("trakt: %s answered %d", path, resp.StatusCode)
	}
}

func traktType(itemType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(itemType)) {
	case "movie":
		return "movie", true
	case "series", "show", "tv":
		return "show", true
	}
	return "", false
}
