package main

import (
	"net/http/httptest"
	"testing"
)

func TestRejectInvalidRequests(t *testing.T) {
	for _, path := range []string{"/api/route?q=http://example.com", "/api/table?q=1,2", "/api/search?q=", "/api/unknown"} {
		w := httptest.NewRecorder()
		api(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 400 && w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
}
func TestCoordinates(t *testing.T) {
	if !coords.MatchString("-84.123456,35.123456;-85.100000,36.000000") {
		t.Fatal("valid coordinates rejected")
	}
}
