package immich

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientSendsHeadersAndDecodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-api-key"); got != "secret" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "immich-exporter/test" {
			t.Errorf("User-Agent = %q", got)
		}
		if r.URL.Path != "/api/search/statistics" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		var body map[string]any
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body["isFavorite"] != true {
			t.Errorf("body = %v (err %v)", body, err)
		}
		_, _ = fmt.Fprint(w, `{"total": 42}`)
	}))
	defer srv.Close()

	c := New(srv.URL+"/api/", "secret", "immich-exporter/test", srv.Client())
	n, err := c.StatTotal(t.Context(), map[string]any{"isFavorite": true})
	if err != nil || n != 42 {
		t.Fatalf("StatTotal = %v, %v; want 42", n, err)
	}
}

func TestClientAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, strings.Repeat("x", 1000), http.StatusForbidden)
	}))
	defer srv.Close()

	err := New(srv.URL, "k", "", srv.Client()).Get(t.Context(), "/queues", nil)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if ae.Status != http.StatusForbidden || ae.Path != "/queues" || ae.Method != http.MethodGet {
		t.Errorf("APIError = %+v", ae)
	}
	if len(ae.Body) > 256 {
		t.Errorf("error body kept %d bytes, want at most 256", len(ae.Body))
	}
	if !StatusIs(err, 401, 403) || StatusIs(err, 404) {
		t.Error("StatusIs should match 403 only")
	}
	if StatusIs(errors.New("dial tcp: refused"), 403) {
		t.Error("StatusIs must not match a transport error")
	}
}

func TestSuggestDropsBlankValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("type"); got != "camera-lens-model" {
			t.Errorf("type = %q", got)
		}
		_, _ = fmt.Fprint(w, `["24mm", "", "  ", "50mm"]`)
	}))
	defer srv.Close()

	got, err := New(srv.URL, "k", "", srv.Client()).Suggest(t.Context(), "camera-lens-model")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "24mm,50mm" {
		t.Errorf("Suggest = %q", got)
	}
}

func TestEachVisitsEveryElement(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/markers":
			_, _ = fmt.Fprint(w, `[{"city":"Tokyo","extra":{"deep":[1,2]}}, {"city":"Osaka"}, {}]`+"\n")
		case "/empty":
			_, _ = fmt.Fprint(w, `[]`)
		case "/object":
			_, _ = fmt.Fprint(w, `{"message":"not a list"}`)
		case "/cut-short":
			_, _ = fmt.Fprint(w, `[{"city":"Tokyo"},{"city":"Os`)
		default:
			http.Error(w, "forbidden", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "k", "", srv.Client())
	type marker struct {
		City string `json:"city"`
	}
	visit := func(path string) (cities []string, err error) {
		err = Each(t.Context(), c, path, func(m marker) { cities = append(cities, m.City) })
		return cities, err
	}

	if got, err := visit("/markers"); err != nil || strings.Join(got, ",") != "Tokyo,Osaka," {
		t.Errorf("Each = %q, %v; want Tokyo, Osaka and an empty city", got, err)
	}
	if got, err := visit("/empty"); err != nil || len(got) != 0 {
		t.Errorf("empty array = %q, %v", got, err)
	}
	if _, err := visit("/object"); err == nil {
		t.Error("an object must not pass for an empty list")
	}
	if got, err := visit("/cut-short"); err == nil {
		t.Errorf("a listing cut short returned %q without an error", got)
	}
	if _, err := visit("/refused"); !StatusIs(err, http.StatusForbidden) {
		t.Errorf("err = %v, want the 403", err)
	}
}

// The error names the way out, as Go's own says only that the authority is unknown.
func TestUnknownCertificateAuthority(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()

	err := New(srv.URL, "k", "", &http.Client{}).Get(t.Context(), "/server/ping", nil)
	if err == nil || !strings.Contains(err.Error(), "SSL_CERT_FILE") {
		t.Errorf("err = %v, want one that names SSL_CERT_FILE", err)
	}
	if err = New(srv.URL, "k", "", srv.Client()).Get(t.Context(), "/server/ping", nil); !StatusIs(err, http.StatusNotFound) {
		t.Errorf("err = %v, want the 404 of a trusted server", err)
	}
}

func TestCheckRedirect(t *testing.T) {
	cases := []struct {
		name, method, from, to, as string
		followed                   bool
	}{
		{"http to https", "GET", "http://photos.test/api/tags", "https://photos.test/api/tags", "GET", true},
		{"another port", "GET", "http://photos.test:2283/api/tags", "https://photos.test/api/tags", "GET", true},
		{"host in another case", "GET", "https://photos.test/api/tags", "https://Photos.test/api/tags/", "GET", true},
		{"a POST kept as one", "POST", "http://photos.test/api/search/statistics", "https://photos.test/api/search/statistics", "POST", true},
		{"a POST turned into a GET", "POST", "http://photos.test/api/search/statistics", "https://photos.test/api/search/statistics", "GET", false},
		{"another host", "GET", "https://photos.test/api/tags", "https://login.test/?next=tags", "GET", false},
		{"a subdomain", "GET", "https://photos.test/api/tags", "https://www.photos.test/api/tags", "GET", false},
		{"https to http", "GET", "https://photos.test/api/tags", "http://photos.test/api/tags", "GET", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			first := httptest.NewRequestWithContext(t.Context(), c.method, c.from, http.NoBody)
			next := httptest.NewRequestWithContext(t.Context(), c.as, c.to, http.NoBody)
			if err := checkRedirect(next, []*http.Request{first}); (err == nil) != c.followed {
				t.Errorf("checkRedirect = %v, want followed=%v", err, c.followed)
			}
			loop := make([]*http.Request, 10)
			for i := range loop {
				loop[i] = first
			}
			if checkRedirect(next, loop) == nil {
				t.Error("the tenth redirect was followed")
			}
		})
	}
}

// Go resends x-api-key wherever a redirect points, which would hand the key to a login page or a parked domain.
func TestClientKeepsTheKeyFromAnotherHost(t *testing.T) {
	var elsewhere atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "photos.test" {
			elsewhere.Add(1)
			return
		}
		http.Redirect(w, r, "http://login.test/", http.StatusFound)
	}))
	defer srv.Close()
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}}

	err := New("http://photos.test/api", "secret", "", hc).Get(t.Context(), "/tags", nil)
	if err == nil || !strings.Contains(err.Error(), "http://login.test") {
		t.Errorf("err = %v, want it to name where the redirect points", err)
	}
	if n := elsewhere.Load(); n != 0 {
		t.Errorf("%d requests reached the other host", n)
	}
	if hc.CheckRedirect != nil {
		t.Error("New changed the caller's client")
	}
}

func TestClientExplainsAnUnreadableAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tags" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, "<!doctype html><html></html>")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"total": "many"}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "k", "", srv.Client())

	var tags []struct{}
	list := Each(t.Context(), c, "/tags", func(struct{}) {})
	for _, err := range []error{c.Get(t.Context(), "/tags", &tags), list} {
		if err == nil || !strings.Contains(err.Error(), "GET /tags") || !strings.Contains(err.Error(), "/api?") {
			t.Errorf("err = %v, want the path and a hint at the base URL", err)
		}
	}
	if _, err := c.StatTotal(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "POST /search/statistics") {
		t.Errorf("err = %v, want it to name the call", err)
	}
}
