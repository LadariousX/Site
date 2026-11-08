package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClientIPPrefersCloudflareHeader(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/l/test", nil)
	r.RemoteAddr = "172.18.0.5:41000"
	if got := clientIP(r); got != "172.18.0.5" {
		t.Errorf("remote addr: got %q", got)
	}

	r.Header.Set("X-Real-IP", "172.18.0.4")
	if got := clientIP(r); got != "172.18.0.4" {
		t.Errorf("X-Real-IP: got %q", got)
	}

	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	if got := clientIP(r); got != "203.0.113.9" {
		t.Errorf("CF-Connecting-IP: got %q", got)
	}
}

func TestStoredIPOnlyForSiteOwnerLinks(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/l/test", nil)
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")

	if got := storedIP(r, ownerEmail); got != "203.0.113.9" {
		t.Errorf("owner link: got %q", got)
	}
	if got := storedIP(r, "someone@example.com"); got != "" {
		t.Errorf("other account's link: got %q", got)
	}
}

func TestVisitorLocationJoinsPresentHeaders(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/l/test", nil)
	if got := visitorLocation(r); got != "" {
		t.Errorf("no headers: got %q", got)
	}

	r.Header.Set("CF-IPCountry", "US")
	if got := visitorLocation(r); got != "US" {
		t.Errorf("country only: got %q", got)
	}

	r.Header.Set("CF-IPCity", "Corpus Christi")
	r.Header.Set("CF-Region", "Texas")
	if got, want := visitorLocation(r), "Corpus Christi, Texas, US"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRequestFieldIsStorableInPostgres(t *testing.T) {
	if got := requestField("/l/a\x00b\xff"); got != "/l/ab" {
		t.Errorf("got %q", got)
	}

	// The cut lands inside a multi-byte rune, which must not leave invalid UTF-8.
	got := requestField(strings.Repeat("a", maxRequestFieldBytes-1) + "é")
	if len(got) > maxRequestFieldBytes || !utf8.ValidString(got) {
		t.Errorf("len %d, valid %v", len(got), utf8.ValidString(got))
	}
}

func TestStatusRecorderKeepsFirstStatus(t *testing.T) {
	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	rec.WriteHeader(http.StatusFound)
	rec.WriteHeader(http.StatusTeapot)
	if rec.status != http.StatusFound {
		t.Errorf("explicit status: got %d", rec.status)
	}

	rec = &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	rec.Write([]byte("body"))
	if rec.status != http.StatusOK {
		t.Errorf("implicit status: got %d", rec.status)
	}
}

func TestBreakAfterSlashes(t *testing.T) {
	tests := map[string]string{
		"https://laydenb.com/l/abc": "https://laydenb.com/<wbr>l/<wbr>abc",
		"https://x.com/l/a<b>&":     "https://x.com/<wbr>l/<wbr>a&lt;b&gt;&amp;",
	}
	for in, want := range tests {
		if got := string(breakAfterSlashes(in)); got != want {
			t.Errorf("breakAfterSlashes(%q) = %q, want %q", in, got, want)
		}
	}
}
