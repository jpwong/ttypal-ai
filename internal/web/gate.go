package web

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// gate is the authentication and anti-CSRF stance shared by the console and
// the session directory: the token in the query string or in a cookie, a Host
// allow-list, and an Origin check for WebSocket handshakes.
//
// The cookie name includes the port, so a directory on 7680 and consoles on
// 7681+ do not overwrite each other even though browsers ignore the port when
// scoping a cookie to a host.
type gate struct {
	token    string
	cookie   string
	allowed  map[string]bool
	wildcard bool
}

func newGate(host, port, token string) *gate {
	g := &gate{
		token:   token,
		cookie:  "ttypal_web_" + port,
		allowed: allowedHosts(host, port),
	}
	switch host {
	case "", "0.0.0.0", "::":
		g.wildcard = true
	}
	return g
}

// guard rejects requests whose Host is not this listener and adds the response
// headers a console page should always have.
func (g *gate) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
		if !g.hostAllowed(r.Host) {
			http.Error(w, "unexpected Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *gate) hostAllowed(hostport string) bool {
	if g.wildcard {
		return true
	}
	return g.allowed[strings.ToLower(hostport)]
}

// checkOrigin implements the gorilla origin policy: a browser page may only
// open the socket when it was served by this gateway. A missing Origin is a
// non-browser client (tests, scripts) and is left to the token.
func (g *gate) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return g.hostAllowed(u.Host)
}

// auth accepts the token from the query string (first visit, links) or from the
// cookie it sets, and answers with a small form when neither matches.
func (g *gate) auth(next http.HandlerFunc, redirect bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tok := r.URL.Query().Get("token"); tok != "" && g.validToken(tok) {
			http.SetCookie(w, &http.Cookie{
				Name:     g.cookie,
				Value:    g.token,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
			// Only a page load is worth redirecting; a POST keeps its method
			// so a rejected write still reads as a rejected write. Assets keep
			// their token so an embedded page can load them without a cookie.
			if redirect && r.URL.Path == "/" &&
				(r.Method == http.MethodGet || r.Method == http.MethodHead) {
				// A cross-site iframe cannot use this cookie: browsers withhold
				// a SameSite=Strict cookie from subframe and subresource
				// requests, so the redirect would land right back on the token
				// form. The desktop shell embeds consoles that way
				// (wails.localhost -> 127.0.0.1), so keep the token on the URL;
				// handleRoot hands it to the page and its assets.
				if r.Header.Get("Sec-Fetch-Dest") != "iframe" {
					// Drop the secret from the address bar and from history.
					http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
					return
				}
			}
			next(w, r)
			return
		}
		if c, err := r.Cookie(g.cookie); err == nil && g.validToken(c.Value) {
			next(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write(tokenPage)
	}
}

func (g *gate) validToken(got string) bool {
	if got == "" || len(got) != len(g.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(g.token)) == 1
}

func allowedHosts(host, port string) map[string]bool {
	out := map[string]bool{}
	add := func(h string) { out[strings.ToLower(net.JoinHostPort(h, port))] = true }
	switch host {
	case "", "0.0.0.0", "::":
		return out // wildcard: hostAllowed accepts everything
	}
	add(host)
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		add("localhost")
		add("127.0.0.1")
		add("::1")
	}
	if host == "localhost" {
		add("127.0.0.1")
		add("::1")
	}
	return out
}
