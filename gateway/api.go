package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func central() string { return strings.TrimRight(os.Getenv("CENTRAL_PRICE_URL"), "/") }
func forward(b submission) {
	k := os.Getenv("CENTRAL_CONTRIBUTOR_KEY")
	if k == "" || central() == "" || central() == env("PUBLIC_URL", "http://127.0.0.1:8803") {
		return
	}
	req, e := http.NewRequest("POST", central()+"/api/collector/price", strings.NewReader(enc(b)))
	if e != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Collector-Key", k)
	sender := *client
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := sender.Do(req)
	if e == nil {
		resp.Body.Close()
	}
}
func (s *server) syncPrices() {
	if central() == "" {
		return
	}
	for {
		time.Sleep(15 * time.Second)
		var at string
		interval := time.Duration(max(1, setting("CENTRAL_PULL_HOURS", 24))*3600) * time.Second
		if s.get("native", "central", interval, &at) {
			time.Sleep(time.Minute)
			continue
		}
		body, e := fetch(context.Background(), central()+"/api/prices/export")
		if e == nil {
			s.mu.Lock()
			e = s.importRates(io.LimitReader(body, 16<<20), false)
			s.mu.Unlock()
			body.Close()
		}
		if e != nil {
			log.Print("Price sync failed")
			time.Sleep(5 * time.Minute)
			continue
		}
		s.put("native", "central", stamp(time.Now()))
	}
}
func (s *server) routes(m *http.ServeMux) {
	m.HandleFunc("GET /health", wrap(func(r *http.Request) (any, error) { return obj{"ok": true, "backend": "go"}, s.db.Ping() }))
	m.HandleFunc("GET /collector.user.js", s.script)
	m.HandleFunc("GET /collector/{key}/teslafare.user.js", s.script)
	for path, f := range map[string]endpoint{
		"POST /api/trip":                              s.legacy,
		"POST /api/trips/{id}/explain":                s.legacy,
		"POST /api/trips/{id}/what-if":                s.legacy,
		"POST /api/trip/prepare":                      s.prepare,
		"POST /api/trips/{id}/geometry":               s.geometry,
		"GET /api/trip/progress/{id}":                 s.progress,
		"POST /api/trip/progress/{id}/skip-pricing":   s.progress,
		"GET /api/collector/queue":                    s.queue,
		"GET /api/collector/next":                     s.queue,
		"GET /api/collector/audit":                    s.review,
		"POST /api/collector/revert":                  s.review,
		"POST /api/collector/{action}":                s.collect,
		"POST /api/chargers/{station}/manual-price":   s.collect,
		"GET /api/prices/status":                      s.prices,
		"GET /api/prices/export":                      s.prices,
		"GET /api/price-sessions/{session}":           s.sessionState,
		"POST /api/price-sessions/{session}/opening":  s.sessionState,
		"POST /api/price-sessions/{session}/captured": s.collect,
		"GET /api/debug/prices":                       s.debug,
		"POST /api/shared-trips":                      s.share,
		"GET /api/shared-trips/{id}":                  s.share,
	} {
		m.HandleFunc(path, wrap(f))
	}
}
