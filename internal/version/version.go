package version

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Current holds the running application version (overridden at build time via -ldflags).
var Current = "1.2.0"

const (
	// DefaultReleaseAPIURL is the GitHub API endpoint for the latest myWA release.
	DefaultReleaseAPIURL = "https://api.github.com/repos/crysanthus/myWA/releases/latest"
	// DefaultReleasePageURL is the fallback human-facing releases page.
	DefaultReleasePageURL = "https://github.com/crysanthus/myWA/releases/latest"

	defaultSuccessTTL = 6 * time.Hour
	defaultFailureTTL = 15 * time.Minute
	maxReleaseNotes   = 2000
)

// UpdateInfo describes the running version vs the latest published release.
type UpdateInfo struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url,omitempty"`
	ReleaseName     string `json:"release_name,omitempty"`
	ReleaseNotes    string `json:"release_notes,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	CheckedAt       string `json:"checked_at,omitempty"`
}

// Checker checks GitHub Releases for newer versions and caches the result in memory.
type Checker struct {
	mu         sync.Mutex
	current    string
	apiURL     string
	httpClient *http.Client
	successTTL time.Duration
	failureTTL time.Duration
	cached     UpdateInfo
	cacheUntil time.Time
	nowFn      func() time.Time
}

// NewChecker constructs an update checker targeting the official myWA GitHub repository.
func NewChecker(current string) *Checker {
	return NewCheckerWithURL(current, DefaultReleaseAPIURL, &http.Client{Timeout: 5 * time.Second})
}

// NewCheckerWithURL constructs an update checker with a custom API URL and HTTP client.
func NewCheckerWithURL(current, apiURL string, client *http.Client) *Checker {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Checker{
		current:    Normalize(current),
		apiURL:     apiURL,
		httpClient: client,
		successTTL: defaultSuccessTTL,
		failureTTL: defaultFailureTTL,
		nowFn:      time.Now,
	}
}

// Normalize trims whitespace and strips a single leading 'v' or 'V'.
func Normalize(v string) string {
	s := strings.TrimSpace(v)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	return strings.TrimSpace(s)
}

type semver struct {
	major      int
	minor      int
	patch      int
	prerelease bool
}

func parseSemver(raw string) (semver, bool) {
	s := Normalize(raw)
	if s == "" {
		return semver{}, false
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	pre := false
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = len(strings.TrimSpace(s[idx+1:])) > 0
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return semver{}, false
	}
	var nums [3]int
	for i, p := range parts {
		if p == "" {
			return semver{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return semver{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{
		major:      nums[0],
		minor:      nums[1],
		patch:      nums[2],
		prerelease: pre,
	}, true
}

// IsNewer returns true if latest is strictly newer than current using semantic version comparison.
func IsNewer(latest, current string) bool {
	lv, lok := parseSemver(latest)
	cv, cok := parseSemver(current)
	if !lok || !cok {
		return false
	}
	if lv.major != cv.major {
		return lv.major > cv.major
	}
	if lv.minor != cv.minor {
		return lv.minor > cv.minor
	}
	if lv.patch != cv.patch {
		return lv.patch > cv.patch
	}
	return cv.prerelease && !lv.prerelease
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
}

// Check returns cached or fresh release update metadata without failing on network errors.
func (c *Checker) Check(ctx context.Context) UpdateInfo {
	c.mu.Lock()
	now := c.nowFn()
	if !c.cacheUntil.IsZero() && now.Before(c.cacheUntil) {
		cached := c.cached
		c.mu.Unlock()
		return cached
	}
	c.mu.Unlock()

	info, ttl := c.fetch(ctx)

	c.mu.Lock()
	c.cached = info
	c.cacheUntil = c.nowFn().Add(ttl)
	c.mu.Unlock()
	return info
}

func (c *Checker) fetch(ctx context.Context) (UpdateInfo, time.Duration) {
	now := c.nowFn().UTC().Format(time.RFC3339)
	fallback := UpdateInfo{
		CurrentVersion: c.current,
		CheckedAt:      now,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiURL, nil)
	if err != nil {
		return fallback, c.failureTTL
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "myWA/"+c.current)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fallback, c.failureTTL
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fallback, c.failureTTL
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&rel); err != nil {
		return fallback, c.failureTTL
	}

	if rel.Draft || rel.Prerelease {
		return UpdateInfo{
			CurrentVersion:  c.current,
			UpdateAvailable: false,
			CheckedAt:       now,
		}, c.successTTL
	}

	latest := Normalize(rel.TagName)
	releaseURL := strings.TrimSpace(rel.HTMLURL)
	if !strings.HasPrefix(releaseURL, "https://") {
		releaseURL = DefaultReleasePageURL
	}

	notes := truncateRunes(strings.TrimSpace(rel.Body), maxReleaseNotes)

	return UpdateInfo{
		CurrentVersion:  c.current,
		LatestVersion:   latest,
		UpdateAvailable: IsNewer(rel.TagName, c.current),
		ReleaseURL:      releaseURL,
		ReleaseName:     strings.TrimSpace(rel.Name),
		ReleaseNotes:    notes,
		PublishedAt:     strings.TrimSpace(rel.PublishedAt),
		CheckedAt:       now,
	}, c.successTTL
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(runes[:maxLen])) + "..."
}
