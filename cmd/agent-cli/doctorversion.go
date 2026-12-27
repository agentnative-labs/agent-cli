package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	itemVersion = "version"

	releaseAPIURL  = "https://api.github.com/repos/agentnative-labs/agent-cli/releases/latest"
	releasePageURL = "https://github.com/agentnative-labs/agent-cli/releases"
	releaseTimeout = 2 * time.Second
	// The whole document must fit to decode, and it carries the release notes and every asset.
	releaseBodyLimit = 256 << 10

	releaseAcceptHeader = "Accept"
	releaseAccept       = "application/vnd.github+json"
	releaseAgentHeader  = "User-Agent"
	releaseUserAgent    = "agent-cli"

	releaseTagPrefix = "v"
	// goreleaser snapshots look like a prerelease but are not a release.
	snapshotMarker = "SNAPSHOT"

	detailLatest      = "%s (latest)"
	detailOutdated    = "%s, latest is %s: " + releasePageURL
	detailDevelopment = "%s (development build, latest release is %s)"
	detailUnchecked   = "%s (latest release not checked: %s)"

	reasonTimeout = "request timed out"
	reasonBadBody = "unusable response body"
	reasonBadTag  = "no usable tag_name in the response"
)

var releasePattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

type releaseRelation int

const (
	// relationAhead covers newer and unparsable versions: neither gets a notice.
	relationAhead releaseRelation = iota
	relationLatest
	relationOlder
)

type release struct {
	numbers    []int
	prerelease string
}

func parseRelease(s string) (release, bool) {
	m := releasePattern.FindStringSubmatch(s)
	if m == nil || strings.Contains(m[4], snapshotMarker) {
		return release{}, false
	}
	r := release{prerelease: m[4]}
	for _, part := range m[1:4] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return release{}, false
		}
		r.numbers = append(r.numbers, n)
	}
	return r, true
}

func compareRelease(running, latest string) releaseRelation {
	a, okA := parseRelease(running)
	b, okB := parseRelease(latest)
	if !okA || !okB {
		return relationAhead
	}
	switch c := slices.Compare(a.numbers, b.numbers); {
	case c < 0, c == 0 && a.prerelease != "" && b.prerelease == "":
		return relationOlder
	case c == 0 && a.prerelease == b.prerelease:
		return relationLatest
	}
	return relationAhead
}

// latestReleaseFrom returns the lookup for the release document at address; the client's Timeout bounds it.
func latestReleaseFrom(address string, client *http.Client) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set(releaseAcceptHeader, releaseAccept)
		req.Header.Set(releaseAgentHeader, releaseUserAgent)
		resp, err := client.Do(req)
		if err != nil {
			return "", requestError(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("HTTP %s", resp.Status)
		}
		var body struct {
			Tag string `json:"tag_name"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, releaseBodyLimit)).Decode(&body); err != nil {
			if timedOut(err) {
				return "", errors.New(reasonTimeout)
			}
			return "", errors.New(reasonBadBody)
		}
		tag := strings.TrimPrefix(body.Tag, releaseTagPrefix)
		if _, ok := parseRelease(tag); !ok {
			return "", errors.New(reasonBadTag)
		}
		return tag, nil
	}
}

func timedOut(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// requestError drops the method and URL that would crowd the reason off the report line.
func requestError(err error) error {
	if timedOut(err) {
		return errors.New(reasonTimeout)
	}
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

var versionSubject = subject{kind: rowVersion, item: itemVersion}

// checkVersion never reports a problem for a failed lookup: being offline is not a fault of the setup.
func checkVersion(r *report, running string, look lookups) {
	latest, err := look.latestRelease(context.Background())
	if err != nil {
		r.add(statusOK, versionSubject, detailUnchecked, running, oneLine(err))
		return
	}
	switch compareRelease(running, latest) {
	case relationOlder:
		r.add(statusMissing, versionSubject, detailOutdated, running, latest)
	case relationLatest:
		r.add(statusOK, versionSubject, detailLatest, running)
	default:
		r.add(statusOK, versionSubject, detailDevelopment, running, latest)
	}
}
