package slack

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	goslack "github.com/slack-go/slack"
)

type captured struct {
	method, path, auth, rawQuery, body string
}

// captureRT records each request it sees and answers with a canned JSON body.
type captureRT struct {
	mu   sync.Mutex
	reqs []captured
	resp string
}

func (c *captureRT) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		if r.ContentLength != int64(len(b)) {
			return nil, io.ErrUnexpectedEOF
		}
	}
	c.mu.Lock()
	c.reqs = append(c.reqs, captured{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.URL.RawQuery, body})
	c.mu.Unlock()
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(c.resp)),
		Request:    r,
	}, nil
}

func testClient(rt http.RoundTripper) *http.Client {
	return &http.Client{Transport: &headerAuthTransport{base: rt}}
}

func TestHeaderAuth_BotTokenMovedFromFormBody(t *testing.T) {
	rt := &captureRT{resp: `{"ok":true,"user":"bot","team":"T","team_id":"T1","user_id":"U1"}`}
	api := goslack.New("hsurr:bot-surrogate", goslack.OptionHTTPClient(testClient(rt)))

	if _, err := api.AuthTest(); err != nil {
		t.Fatalf("AuthTest: %v", err)
	}
	if len(rt.reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(rt.reqs))
	}
	got := rt.reqs[0]
	if got.auth != "Bearer hsurr:bot-surrogate" {
		t.Errorf("Authorization = %q", got.auth)
	}
	if strings.Contains(got.body, "token") || strings.Contains(got.rawQuery, "token") {
		t.Errorf("token still in request: body=%q query=%q", got.body, got.rawQuery)
	}
}

func TestHeaderAuth_PostMessageKeepsOtherFields(t *testing.T) {
	rt := &captureRT{resp: `{"ok":true,"channel":"C1","ts":"1.2"}`}
	api := goslack.New("hsurr:bot", goslack.OptionHTTPClient(testClient(rt)))

	if _, _, err := api.PostMessage("C1", goslack.MsgOptionText("hello & bye", false)); err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	got := rt.reqs[0]
	form, _ := url.ParseQuery(got.body)
	if form.Has("token") {
		t.Errorf("token still in body")
	}
	if form.Get("channel") != "C1" || form.Get("text") != "hello & bye" {
		t.Errorf("form fields lost: %v", form)
	}
	if got.auth != "Bearer hsurr:bot" {
		t.Errorf("Authorization = %q", got.auth)
	}
}

func TestHeaderAuth_AppTokenConnectionsOpen(t *testing.T) {
	rt := &captureRT{resp: `{"ok":true,"url":"wss://wss-primary.slack.com/link/?ticket=x"}`}
	api := goslack.New("", goslack.OptionAppLevelToken("hsurr:app-surrogate"), goslack.OptionHTTPClient(testClient(rt)))

	if _, _, err := api.StartSocketModeContext(context.Background()); err != nil {
		t.Fatalf("StartSocketModeContext: %v", err)
	}
	got := rt.reqs[0]
	if got.path != "/api/apps.connections.open" {
		t.Errorf("path = %q", got.path)
	}
	if got.auth != "Bearer hsurr:app-surrogate" {
		t.Errorf("Authorization = %q", got.auth)
	}
	if strings.Contains(got.body, "token") || strings.Contains(got.rawQuery, "token") {
		t.Errorf("token still in request: body=%q query=%q", got.body, got.rawQuery)
	}
}

func TestHeaderAuth_QueryToken(t *testing.T) {
	rt := &captureRT{resp: `{}`}
	req, _ := http.NewRequest(http.MethodGet, "https://slack.com/api/x?token=hsurr:q&a=1", nil)
	if _, err := testClient(rt).Do(req); err != nil {
		t.Fatal(err)
	}
	got := rt.reqs[0]
	if got.auth != "Bearer hsurr:q" || got.rawQuery != "a=1" {
		t.Errorf("auth=%q query=%q", got.auth, got.rawQuery)
	}
	if req.URL.RawQuery != "token=hsurr:q&a=1" {
		t.Errorf("caller's request was modified: %q", req.URL.RawQuery)
	}
}

func TestHeaderAuth_ExistingHeaderKept(t *testing.T) {
	rt := &captureRT{resp: `{}`}
	req, _ := http.NewRequest(http.MethodPost, "https://slack.com/api/x", strings.NewReader("token=other&a=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer keep")
	if _, err := testClient(rt).Do(req); err != nil {
		t.Fatal(err)
	}
	got := rt.reqs[0]
	if got.auth != "Bearer keep" || got.body != "a=1" {
		t.Errorf("auth=%q body=%q", got.auth, got.body)
	}
}

func TestHeaderAuth_NonSlackHostUntouched(t *testing.T) {
	rt := &captureRT{resp: `{}`}
	req, _ := http.NewRequest(http.MethodPost, "https://example.com/api/x", strings.NewReader("token=t&a=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := testClient(rt).Do(req); err != nil {
		t.Fatal(err)
	}
	got := rt.reqs[0]
	if got.auth != "" || got.body != "token=t&a=1" {
		t.Errorf("auth=%q body=%q", got.auth, got.body)
	}
}

func TestIsSlackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"slack.com": true, "files.slack.com": true, "SLACK.COM:443": true,
		"evilslack.com": false, "slack.com.evil.io": false, "127.0.0.1:8080": false,
	} {
		if got := isSlackHost(host); got != want {
			t.Errorf("isSlackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestTokenMatchesKind(t *testing.T) {
	cases := []struct {
		tok, prefix string
		want        bool
	}{
		{"xoxb-1", "xoxb-", true},
		{"xapp-1", "xapp-", true},
		{"hsurr:abc", "xoxb-", true},
		{"hsurr:abc", "xapp-", true},
		{"xoxb-1", "xapp-", false},
		{"xoxp-1", "xoxb-", false},
		{"xapp-1", "xoxb-", false},
		{"", "xoxb-", false},
	}
	for _, c := range cases {
		if got := TokenMatchesKind(c.tok, c.prefix); got != c.want {
			t.Errorf("TokenMatchesKind(%q, %q) = %v, want %v", c.tok, c.prefix, got, c.want)
		}
	}
}
