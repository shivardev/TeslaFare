package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"log"
	_ "modernc.org/sqlite"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type obj = map[string]any
type server struct {
	engine                engine
	db                    *sql.DB
	front, public, helper string
	mu                    sync.Mutex
	catalogMu             sync.Mutex
	sites                 []site
	expires               time.Time
	leases                map[string]time.Time
	paused                time.Time
	saved                 int
	recent                []string
	jobs                  sync.Map
	slots                 chan struct{}
}
type issue struct {
	status  int
	message string
}

func (e issue) Error() string   { return e.message }
func bad(msg string) error      { return issue{422, msg} }
func notFound(msg string) error { return issue{404, msg} }
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

type endpoint func(*http.Request) (any, error)

func wrap(fn endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		if err != nil {
			e, ok := err.(issue)
			if !ok {
				log.Printf("API error: %v", err)
				e = issue{500, "Could not complete the request"}
			}
			respond(w, e.status, obj{"detail": e.message})
			return
		}
		status := 200
		if r.Method == "POST" && r.URL.Path == "/api/shared-trips" {
			status = 201
		}
		respond(w, status, v)
	}
}
func read(r *http.Request, v any) error {
	if json.NewDecoder(r.Body).Decode(v) != nil {
		return bad("Invalid JSON request")
	}
	return nil
}
func enc(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000+00:00") }
func env(k, d string) string {
	if s, ok := os.LookupEnv(k); ok {
		return s
	}
	return d
}
func enabled(k string, def bool) bool {
	s, ok := os.LookupEnv(k)
	if !ok {
		return def
	}
	switch strings.ToLower(s) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}
func openServer(path, front, public string) (*server, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS cache(namespace TEXT,key TEXT,value_json TEXT,fetched_at TEXT,PRIMARY KEY(namespace,key));
 CREATE TABLE IF NOT EXISTS trip_shares(id TEXT PRIMARY KEY,value_json TEXT,created_at TEXT,expires_at TEXT);
 CREATE TABLE IF NOT EXISTS pricing_debug(station_id TEXT PRIMARY KEY,station_name TEXT,tesla_url TEXT,fetched_at TEXT,status TEXT,schedule_json TEXT,error TEXT);
 CREATE TABLE IF NOT EXISTS rates(id TEXT PRIMARY KEY,record TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS audit(id INTEGER PRIMARY KEY,entry TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS metadata(key TEXT PRIMARY KEY,value TEXT);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &server{db: db, front: front, public: public, leases: map[string]time.Time{}, slots: make(chan struct{}, 2)}, nil
}
func (s *server) get(ns, k string, age time.Duration, v any) bool {
	var raw, at string
	if s.db.QueryRow("SELECT value_json,fetched_at FROM cache WHERE namespace=? AND key=?", ns, k).Scan(&raw, &at) != nil {
		return false
	}
	t, err := time.Parse(time.RFC3339, at)
	return err == nil && time.Since(t) < age && json.Unmarshal([]byte(raw), v) == nil
}
func (s *server) put(ns, k string, v any) error {
	_, err := s.db.Exec("INSERT OR REPLACE INTO cache(namespace,key,value_json,fetched_at) VALUES(?,?,?,?)", ns, k, enc(v), stamp(time.Now()))
	return err
}
func (s *server) share(r *http.Request) (any, error) {
	if r.Method == "GET" {
		id := r.PathValue("id")
		var data, exp string
		err := s.db.QueryRow("SELECT value_json,expires_at FROM trip_shares WHERE id=? AND expires_at>?", id, stamp(time.Now())).Scan(&data, &exp)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("This shared trip was not found or has expired.")
		}
		if err != nil {
			return nil, err
		}
		var v obj
		if err = json.Unmarshal([]byte(data), &v); err != nil {
			return nil, err
		}
		trip, _ := v["trip"].(obj)
		plan, _ := v["selected_plan"].(obj)
		request, _ := v["request"].(obj)
		scrubShare(trip, plan, request)
		v["id"] = id
		v["expires_at"] = exp
		return v, nil
	}
	var body struct {
		Trip    obj
		Plan    obj `json:"selected_plan"`
		Request obj
	}
	if read(r, &body) != nil || body.Trip["origin"] == nil || body.Trip["plans"] == nil || body.Plan["departure_time"] == nil {
		return nil, bad("Invalid trip snapshot")
	}
	allowed := obj{}
	for _, k := range strings.Fields("prefer_margin setup_minutes min_stop_saving observed_wh_per_mile from_location to_location stops fallback_price_per_kwh starting_soc min_charger_soc destination_soc vehicle_profile_id custom_battery_usable_kwh custom_highway_wh_per_mile custom_peak_charge_kw desired_departure_time departure_window_hours excluded_station_ids use_charger_cache") {
		if v, ok := body.Request[k]; ok {
			allowed[k] = v
		}
	}
	scrubShare(body.Trip, body.Plan, allowed)
	id := uuid.NewString()
	now := time.Now()
	expires := stamp(now.Add(time.Duration(max(1, setting("TRIP_SHARE_DAYS", 7))*86400) * time.Second))
	_, err := s.db.Exec("DELETE FROM trip_shares WHERE expires_at<=?", stamp(now))
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec("INSERT INTO trip_shares VALUES(?,?,?,?)", id, enc(obj{"trip": body.Trip, "selected_plan": body.Plan, "request": allowed}), stamp(now), expires)
	return obj{"id": id, "url": s.front + "/trip/" + id, "expires_at": expires}, err
}
func (s *server) debug(r *http.Request) (any, error) {
	rows, err := s.db.Query("SELECT station_id,station_name,tesla_url,fetched_at,status,schedule_json,error FROM pricing_debug ORDER BY fetched_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []obj{}
	for rows.Next() {
		var id, name, url, at, status, raw, msg *string
		if err = rows.Scan(&id, &name, &url, &at, &status, &raw, &msg); err != nil {
			return nil, err
		}
		var schedule any
		if raw != nil {
			json.Unmarshal([]byte(*raw), &schedule)
		}
		data = append(data, obj{"station_id": id, "station_name": name, "tesla_url": url, "fetched_at": at, "status": status, "schedule": schedule, "error": msg})
	}
	return obj{"rows": data}, rows.Err()
}
