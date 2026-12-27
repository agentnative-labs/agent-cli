package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	fakeLatest    = "0.2.0"
	slowTimeout   = 20 * time.Millisecond
	serverTimeout = 5 * time.Second
)

func TestCompareRelease(t *testing.T) {
	cases := []struct {
		running, latest string
		want            releaseRelation
	}{
		{"0.2.0", "0.2.0", relationLatest},
		{"0.2.0-rc.1", "0.2.0-rc.1", relationLatest},
		{"0.1.9", "0.2.0", relationOlder},
		{"0.9.0", "0.10.0", relationOlder},
		{"1.2.3", "2.0.0", relationOlder},
		{"0.2.0-rc.1", "0.2.0", relationOlder},
		{"0.2.0", "0.1.9", relationAhead},
		{"0.2.0", "0.2.0-rc.1", relationAhead},
		{"0.2.0-rc.1", "0.2.0-rc.2", relationAhead},
		{"dev", "0.2.0", relationAhead},
		{"0.0.0-SNAPSHOT-a8b3fe2", "0.2.0", relationAhead},
		{"0.1", "0.2.0", relationAhead},
		{"v0.1.0", "0.2.0", relationAhead},
		{"99999999999999999999.0.0", "0.2.0", relationAhead},
		{"0.1.0", "nightly", relationAhead},
	}
	for _, tc := range cases {
		if got := compareRelease(tc.running, tc.latest); got != tc.want {
			t.Errorf("compareRelease(%q, %q) = %d, want %d", tc.running, tc.latest, got, tc.want)
		}
	}
}

func fetchFrom(t *testing.T, timeout time.Duration, h http.HandlerFunc) (string, error) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.Timeout = timeout
	return latestReleaseFrom(srv.URL, client)(context.Background())
}

func TestLatestRelease(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr string
	}{
		{"tag", http.StatusOK, `{"tag_name":"v0.2.0","name":"x"}`, fakeLatest, ""},
		{"not found", http.StatusNotFound, `{}`, "", "HTTP 404 Not Found"},
		{"malformed", http.StatusOK, `{"tag_name":`, "", reasonBadBody},
		{"oversized", http.StatusOK, `{"body":"` + strings.Repeat("x", releaseBodyLimit) + `","tag_name":"v0.2.0"}`, "", reasonBadBody},
		{"empty tag", http.StatusOK, `{"tag_name":""}`, "", reasonBadTag},
		{"odd tag", http.StatusOK, `{"tag_name":"nightly"}`, "", reasonBadTag},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fetchFrom(t, serverTimeout, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			if got != tc.want || msg != tc.wantErr {
				t.Errorf("got %q, %q; want %q, %q", got, msg, tc.want, tc.wantErr)
			}
		})
	}
}

func TestLatestReleaseTimeout(t *testing.T) {
	// The handler waits for the client to give up, before the headers and in the middle of the body.
	for name, partial := range map[string]string{"headers": "", "body": `{"tag_name":`} {
		t.Run(name, func(t *testing.T) {
			_, err := fetchFrom(t, slowTimeout, func(w http.ResponseWriter, r *http.Request) {
				if partial != "" {
					_, _ = io.WriteString(w, partial)
					_ = http.NewResponseController(w).Flush()
				}
				<-r.Context().Done()
			})
			if err == nil || err.Error() != reasonTimeout {
				t.Errorf("err = %v, want %q", err, reasonTimeout)
			}
		})
	}
}

func TestLatestReleaseRequest(t *testing.T) {
	var got *http.Request
	_, err := fetchFrom(t, serverTimeout, func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = io.WriteString(w, `{"tag_name":"v0.2.0"}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodGet || got.Header.Get(releaseAgentHeader) != releaseUserAgent || got.Header.Get(releaseAcceptHeader) != releaseAccept {
		t.Errorf("request %s %v", got.Method, got.Header)
	}
	for _, name := range []string{"Authorization", "Cookie"} {
		if v := got.Header.Get(name); v != "" {
			t.Errorf("%s header sent: %q", name, v)
		}
	}
}

func TestDoctorVersionRow(t *testing.T) {
	cases := []struct {
		name, running, status, detail string
		err                           error
	}{
		{"latest", fakeLatest, statusOK, fmt.Sprintf(detailLatest, fakeLatest), nil},
		{"older", "0.1.0", statusMissing, fmt.Sprintf(detailOutdated, "0.1.0", fakeLatest), nil},
		{"development", "dev", statusOK, fmt.Sprintf(detailDevelopment, "dev", fakeLatest), nil},
		{"unchecked", "0.1.0", statusOK, fmt.Sprintf(detailUnchecked, "0.1.0", reasonTimeout), errors.New(reasonTimeout)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := doctorEnv(t, doctorConfig)
			previous := version
			t.Cleanup(func() { version = previous })
			version = tc.running
			look := presentLookups()
			look.latestRelease = func(context.Context) (string, error) { return fakeLatest, tc.err }
			first, _, _ := strings.Cut(runDoctor(t, look, "--cwd", cwd), "\n")
			want := []string{tc.status, itemVersion, tc.detail}
			if got := strings.SplitN(strings.Join(strings.Fields(first), " "), " ", len(want)); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("first row %q, want %q", first, want)
			}
		})
	}
}
