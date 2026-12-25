// TeslaFare Lite serves the SPA and a bounded set of upstream requests.
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed dist/*
var assets embed.FS
var upstream = http.Client{Timeout: 35 * time.Second}
var coords = regexp.MustCompile(`^-?[0-9]{1,3}(\.[0-9]{1,9})?,-?[0-9]{1,2}(\.[0-9]{1,9})?(;-?[0-9]{1,3}(\.[0-9]{1,9})?,-?[0-9]{1,2}(\.[0-9]{1,9})?){1,60}$`)
var slots = make(chan struct{}, 4)
var catalog struct {
	sync.Mutex
	data    []byte
	expires time.Time
}

func api(w http.ResponseWriter, r *http.Request) {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		http.Error(w, "Busy, retry shortly", 503)
		return
	}
	q := r.URL.Query().Get("q")
	var target string
	switch r.URL.Path {
	case "/api/sites":
		catalog.Lock()
		defer catalog.Unlock()
		if time.Now().Before(catalog.expires) {
			sendSites(w)
			return
		}
		target = "https://supercharge.info/service/supercharge/allSites"
	case "/api/search":
		if len(q) < 2 || len(q) > 240 {
			http.Error(w, "Invalid address", 400)
			return
		}
		target = "https://photon.komoot.io/api/?limit=1&q=" + url.QueryEscape(q)
	case "/api/route", "/api/table":
		if !coords.MatchString(q) {
			http.Error(w, "Check coordinates or reduce stops", 400)
			return
		}
		target = "https://router.project-osrm.org/" + strings.TrimPrefix(r.URL.Path, "/api/") + "/v1/driving/" + q
		if r.URL.Path == "/api/table" {
			target += "?annotations=distance,duration"
		} else {
			target += "?overview=simplified&geometries=geojson"
		}
	default:
		http.NotFound(w, r)
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), "GET", target, nil)
	req.Header.Set("User-Agent", "TeslaFare/1.0 (github.com/shivardev/TeslaFare)")
	resp, err := upstream.Do(req)
	if err == nil {
		defer resp.Body.Close()
	}
	if err != nil || resp.StatusCode != 200 {
		if r.URL.Path == "/api/sites" && catalog.data != nil {
			sendSites(w)
			return
		}
		http.Error(w, "Provider unavailable for "+r.URL.Path, 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	body := io.LimitReader(resp.Body, 32<<20)
	if r.URL.Path != "/api/sites" {
		io.Copy(w, body)
		return
	}
	// Decode one record at a time on low-memory hosts.
	d := json.NewDecoder(body)
	if tok, _ := d.Token(); tok != json.Delim('[') {
		http.Error(w, "Invalid catalog", 502)
		return
	}
	type site struct {
		LocationID    string
		Name          string
		Status        string
		GPS           struct{ Latitude, Longitude float64 }
		PowerKilowatt float64
	}
	var rows [][]any
	for d.More() {
		var s site
		if d.Decode(&s) != nil {
			http.Error(w, "Invalid station", 502)
			return
		}
		if s.LocationID != "" && (strings.HasPrefix(s.Status, "OPEN") || s.Status == "EXPANDING") {
			rows = append(rows, []any{s.LocationID, s.Name, s.GPS.Longitude, s.GPS.Latitude, s.PowerKilowatt})
		}
	}
	if tok, _ := d.Token(); tok != json.Delim(']') || len(rows) == 0 {
		http.Error(w, "Incomplete catalog", 502)
		return
	}
	catalog.data, _ = json.Marshal(rows)
	catalog.expires = time.Now().Add(12 * time.Hour)
	sendSites(w)
}
func sendSites(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private,max-age=3600")
	w.Write(catalog.data)
}
func main() {
	addr := flag.String("listen", "127.0.0.1:8801", "HTTP address")
	file := flag.String("prices", "", "optional price snapshot with prices object")
	flag.Parse()
	root, _ := fs.Sub(assets, "dist")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.FS(root)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"ok":true}`) })
	mux.HandleFunc("GET /api/", api)
	if *file != "" {
		b, err := os.ReadFile(*file)
		if err != nil || !json.Valid(b) {
			log.Fatal("Invalid price file")
		}
		mux.HandleFunc("GET /prices.json", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write(b)
		})
	}
	log.Printf("TeslaFare listening on %s", *addr)
	log.Fatal((&http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 60 * time.Second}).ListenAndServe())
}
