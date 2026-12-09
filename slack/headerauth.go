package slack

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// HTTPClient returns the *http.Client slackline uses for every Slack Web API
// call. Its transport moves the token out of the request (form body or query
// string) and into an "Authorization: Bearer" header.
//
// slack-go sends the token as a "token" form field on most Web API calls.
// Header auth is standard for Slack's Web API and works for real tokens, and
// it is the only form that credential proxies which rewrite the Authorization
// header (for example a vault that swaps a surrogate string such as
// "hsurr:..." for the real token) can handle.
func HTTPClient() *http.Client {
	return &http.Client{Transport: &headerAuthTransport{base: http.DefaultTransport}}
}

type headerAuthTransport struct {
	base http.RoundTripper
}

func isSlackHost(host string) bool {
	host = strings.ToLower(host)
	if h, _, ok := strings.Cut(host, ":"); ok {
		host = h
	}
	return host == "slack.com" || strings.HasSuffix(host, ".slack.com")
}

func (t *headerAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || !isSlackHost(req.URL.Host) {
		return t.base.RoundTrip(req)
	}

	token := ""
	var newURL *url.URL
	var newBody []byte
	bodyChanged := false

	// Token in the query string (GET-style calls).
	if q := req.URL.Query(); q.Has("token") {
		token = q.Get("token")
		q.Del("token")
		u := *req.URL
		u.RawQuery = q.Encode()
		newURL = &u
	}

	// Token in a urlencoded form body (slack-go's usual POST).
	if req.Body != nil && req.Body != http.NoBody && isFormURLEncoded(req.Header.Get("Content-Type")) {
		raw, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		newBody = raw
		bodyChanged = true // body was consumed; it must be replaced either way
		if form, err := url.ParseQuery(string(raw)); err == nil && form.Has("token") {
			if token == "" {
				token = form.Get("token")
			}
			form.Del("token")
			newBody = []byte(form.Encode())
		}
	}

	if newURL == nil && !bodyChanged {
		return t.base.RoundTrip(req)
	}

	// RoundTrippers must not modify the caller's request.
	r := req.Clone(req.Context())
	if newURL != nil {
		r.URL = newURL
	}
	if bodyChanged {
		b := newBody
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
		r.ContentLength = int64(len(b))
		r.Header.Set("Content-Length", strconv.Itoa(len(b)))
	}
	if token != "" && r.Header.Get("Authorization") == "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return t.base.RoundTrip(r)
}

func isFormURLEncoded(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && mt == "application/x-www-form-urlencoded"
}

// knownTokenPrefixes are the prefixes of real Slack token types.
var knownTokenPrefixes = []string{"xoxb-", "xoxp-", "xoxa-", "xoxe-", "xoxr-", "xoxs-", "xapp-"}

// TokenMatchesKind reports whether tok could be a token of the kind named by
// prefix (e.g. "xoxb-" or "xapp-"). A token with that prefix matches. A token
// with a different real Slack prefix does not (it was pasted into the wrong
// slot). Any other non-empty string, such as a vault surrogate ("hsurr:..."),
// is accepted as opaque and left for Slack (or the proxy) to validate.
func TokenMatchesKind(tok, prefix string) bool {
	if tok == "" {
		return false
	}
	if strings.HasPrefix(tok, prefix) {
		return true
	}
	for _, p := range knownTokenPrefixes {
		if strings.HasPrefix(tok, p) {
			return false
		}
	}
	return true
}
