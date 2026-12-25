package main

import (
	"net/http/httptest"
	"testing"
)

func TestBoundary(t *testing.T) {
	host := "https://planner.example.org"
	_, h := fixture(t)
	for _, c := range []struct {
		method, path, site string
		status             int
	}{
		{"OPTIONS", "/api/trip", host, 204}, {"GET", "/health", host, 200}, {"GET", "/collector.user.js", "", 200},
		{"POST", "/api/trip", host + ".invalid", 403}, {"GET", "/static/app.js", host, 404}, {"GET", "/", host, 404},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Header.Set("Origin", c.site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.status || (c.site == host) != (w.Header().Get("Access-Control-Allow-Origin") == host) {
			t.Errorf("%+v: %d", c, w.Code)
		}
	}
}
