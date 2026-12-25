package main

import (
	"flag"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func origin(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme+"://"+u.Host != s || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))) {
		return nil
	}
	return u
}

func handler(api *server) http.Handler {
	frontend := api.front
	mux := http.NewServeMux()
	api.routes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Origin") == frontend {
			w.Header().Set("Access-Control-Allow-Origin", frontend)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Collector-Key")
			if r.Method == "OPTIONS" {
				w.WriteHeader(204)
				return
			}
		} else if r.Header.Get("Origin") != "" && !(r.Header.Get("Origin") == "https://www.tesla.com" && (strings.HasPrefix(r.URL.Path, "/api/collector/") || strings.HasPrefix(r.URL.Path, "/api/price-sessions/"))) {
			http.Error(w, "Unexpected origin", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		mux.ServeHTTP(w, r)
	})
}
func main() {
	listen := flag.String("listen", "127.0.0.1:8803", "API listener")
	frontend := flag.String("frontend", env("FRONTEND_URL", "http://127.0.0.1:8802"), "exact public frontend origin")
	db := flag.String("db", ".data/native.sqlite3", "SQLite database for the native API")
	seed := flag.String("seed", "app/data/price_seed.json", "Initial knowledge file")
	helper := flag.String("helper", "app/static/collector.user.js", "Helper template")
	public := flag.String("public", env("PUBLIC_URL", "http://127.0.0.1:8803"), "API origin")
	flag.Parse()
	if origin(*frontend) == nil || origin(*public) == nil {
		log.Fatal("Invalid frontend or API origin")
	}
	if e := os.MkdirAll(filepath.Dir(*db), 0700); e != nil {
		log.Fatal(e)
	}
	a, e := openServer(*db, *frontend, *public)
	if e != nil {
		log.Fatal(e)
	}
	if *seed != "" {
		if e = a.importFile(*seed); e != nil {
			log.Fatal(e)
		}
	}
	b, e := os.ReadFile(*helper)
	if e != nil {
		log.Fatal(e)
	}
	a.helper = string(b)
	if e = a.loadOptimizer(*helper); e != nil {
		log.Fatal(e)
	}
	go a.syncPrices()
	srv := http.Server{Addr: *listen, Handler: handler(a), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
