// A stand-in for squirrel's dashboard login, for spike 0005 only: a password login that sets a session cookie, an
// /auth/check endpoint for Caddy's forward_auth, and a page that embeds Syncthing's GUI.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"sync"
)

const password = "spike-password"

var (
	mu       sync.Mutex
	sessions = map[string]bool{}
)

func loggedIn(r *http.Request) bool {
	c, err := r.Cookie("sq_session")
	if err != nil {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	return sessions[c.Value]
}

// safeOrigin rejects cross-site state-changing requests: Caddy's forward_auth passes the original method in
// X-Forwarded-Method and the browser's Sec-Fetch-Site and Origin headers along with the cookie.
func safeOrigin(r *http.Request) bool {
	switch r.Header.Get("X-Forwarded-Method") {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin"
	}
	o := r.Header.Get("Origin")
	return o == "" || o == "http://"+r.Header.Get("X-Forwarded-Host")
}

func main() {
	http.HandleFunc("/auth/check", func(w http.ResponseWriter, r *http.Request) {
		if !loggedIn(r) {
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		if !safeOrigin(r) {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	http.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.FormValue("password")), []byte(password)) != 1 {
			http.Error(w, "wrong password", http.StatusUnauthorized)
			return
		}
		b := make([]byte, 32)
		rand.Read(b)
		id := hex.EncodeToString(b)
		mu.Lock()
		sessions[id] = true
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sq_session", Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if !loggedIn(r) {
			fmt.Fprint(w, `<form method="post" action="/login"><input type="password" name="password"><button>Log in</button></form>`)
			return
		}
		fmt.Fprint(w, `<!doctype html><title>Squirrel</title><nav>Squirrel dashboard · <b>Syncthing</b></nav>
<iframe id="st" src="/syncthing/" style="width:100%;height:90vh;border:0"></iframe>`)
	})
	log.Fatal(http.ListenAndServe(":9000", nil))
}
