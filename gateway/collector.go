package main

import (
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type session struct {
	Stations []string                      `json:"stations"`
	Captured map[string][2]json.RawMessage `json:"captured"`
	Failed   map[string]string             `json:"failed"`
	Opening  map[string]time.Time          `json:"opening"`
}

func (s *server) session(k string) (session, bool) {
	v := session{Captured: map[string][2]json.RawMessage{}, Opening: map[string]time.Time{}, Failed: map[string]string{}}
	ok := s.get("price_session", k, day, &v)
	return v, ok
}
func (v session) saved(id string) (record, bool) {
	a, ok := v.Captured[id]
	var rec record
	if !ok || json.Unmarshal(a[0], &rec.Updated) != nil || json.Unmarshal(a[1], &rec.P) != nil {
		return rec, false
	}
	return rec, rec.P.usable()
}
func keys() map[string]string {
	m := map[string]string{}
	if k := os.Getenv("COLLECTOR_KEY"); k != "" {
		m[k] = "owner"
	}
	for _, pair := range strings.Split(os.Getenv("CONTRIBUTOR_KEYS"), ",") {
		a, b, _ := strings.Cut(pair, ":")
		if strings.TrimSpace(a) != "" && strings.TrimSpace(b) != "" {
			m[strings.TrimSpace(b)] = strings.TrimSpace(a)
		}
	}
	return m
}
func identify(key string) (string, error) {
	all := keys()
	for k, name := range all {
		if key != "" && hmac.Equal([]byte(key), []byte(k)) {
			return name, nil
		}
	}
	if enabled("REQUIRE_COLLECTOR_KEY", false) {
		if len(all) == 0 {
			return "", issue{503, "Price collection disabled"}
		}
		return "", issue{401, "Wrong collector key"}
	}
	return "", nil
}
func contributor(r *http.Request) string {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if header := os.Getenv("CLIENT_IP_HEADER"); header != "" && r.Header.Get(header) != "" {
		ip = strings.TrimSpace(strings.Split(r.Header.Get(header), ",")[0])
	}
	return hash(env("COLLECTOR_KEY", "teslafare") + "|" + ip)[:12]
}
func (s *server) script(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key != "" {
		if _, e := identify(key); e != nil {
			respond(w, 401, obj{"detail": "Invalid key"})
			return
		}
	}
	text := strings.Replace(s.helper, "// @include      __SERVER__/*", "// @include      __SERVER__/*\n// @include      __FRONTEND__/*", 1)
	text = strings.NewReplacer("__SERVER__", s.public, "__FRONTEND__", s.front, "__HOST__", origin(s.public).Hostname(), "'__KEY__'", enc(key)).Replace(text)
	w.Header().Set("Content-Type", "text/javascript")
	fmt.Fprint(w, text)
}
func limit(r *http.Request, key string, d, maxN int) int {
	v, e := strconv.Atoi(r.URL.Query().Get(key))
	if e != nil {
		return d
	}
	return min(maxN, max(1, v))
}
func (s *server) queue(r *http.Request) (any, error) {
	next := strings.HasSuffix(r.URL.Path, "/next")
	if next {
		if _, e := identify(r.Header.Get("X-Collector-Key")); e != nil {
			return nil, e
		}
	}
	sites, e := s.catalog(r.Context())
	if e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var pause any
	if s.paused.After(now) {
		pause = stamp(s.paused)
		if next {
			return obj{"items": []obj{}, "paused_until": pause, "remaining": nil, "saved_this_session": s.saved}, nil
		}
	}
	records, e := s.rates()
	if e != nil {
		return nil, e
	}
	fresh := setting("PRICE_FRESH_HOURS", 24)
	countries := strings.Split(strings.ReplaceAll(env("PRICE_REFRESH_COUNTRIES", "USA"), " ", ""), ",")
	rank := map[string]int{}
	for i, k := range s.recent {
		rank[k] = len(s.recent) - i
	}
	counts := map[string]int{"fresh": 0, "missing": 0, "stale": 0, "total": 0}
	type entry struct {
		i, rank int
		status  string
		age     float64
	}
	entries := []entry{}
	for i, c := range sites {
		if countries[0] != "" && !slices.Contains(countries, c.Country) {
			continue
		}
		counts["total"]++
		p := records[c.ID].P
		state := "missing"
		age := -1.
		if p.usable() {
			if t, e := time.Parse(time.RFC3339, p.At); e == nil {
				age = max(0, now.Sub(t).Hours())
				if age < fresh {
					counts["fresh"]++
					continue
				}
			}
			state = "stale"
			counts["stale"]++
		} else {
			if p != nil {
				state = "failed"
			}
			counts["missing"]++
		}
		if next && s.leases[c.ID].After(now) {
			continue
		}
		entries = append(entries, entry{i, rank[c.ID], state, age})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if (a.status == "stale") != (b.status == "stale") {
			return b.status == "stale"
		}
		if a.age < 0 || b.age < 0 {
			return a.age < b.age
		}
		return a.age > b.age
	})
	n := limit(r, "limit", 60, 200)
	if next {
		n = limit(r, "count", 1, 5)
	}
	items := []obj{}
	for _, a := range entries[:min(n, len(entries))] {
		c := sites[a.i]
		var age any
		if a.age >= 0 {
			age = math.RoundToEven(a.age*10) / 10
		}
		items = append(items, obj{"station_id": c.ID, "name": c.Name, "address": c.Address, "status": a.status, "age_hours": age, "on_recent_route": a.rank > 0, "tesla_url": "https://www.tesla.com/findus?location=" + url.QueryEscape(c.ID)})
		if next {
			s.leases[c.ID] = now.Add(180 * time.Second)
		}
	}
	if next {
		return obj{"items": items, "paused_until": nil, "remaining": counts["stale"] + counts["missing"], "saved_this_session": s.saved}, nil
	}
	required := enabled("REQUIRE_COLLECTOR_KEY", false)
	return obj{"items": items, "counts": counts, "fresh_hours": fresh, "collector_enabled": !required || len(keys()) > 0, "key_required": required, "paused_until": pause}, nil
}

type submission struct {
	ID          string          `json:"station_id"`
	IDs         []string        `json:"station_ids"`
	Page        string          `json:"page_url"`
	Request     string          `json:"request_url"`
	Payload     json.RawMessage `json:"payload"`
	Failed      string
	Contributor string
	Rate        float64 `json:"price_per_kwh"`
}

func (s *server) sessionState(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := r.PathValue("session")
	v, ok := s.session(key)
	if !ok {
		return nil, notFound("Planner session expired")
	}
	if r.Method == "POST" {
		var b submission
		if read(r, &b) != nil || len(b.IDs) > 20 {
			return nil, bad("Invalid station list")
		}
		for _, id := range b.IDs {
			if slices.Contains(v.Stations, id) {
				v.Opening[id] = time.Now().Add(90 * time.Second)
				delete(v.Failed, id)
			}
		}
		return obj{"ok": true}, s.put("price_session", key, v)
	}
	records, e := s.rates()
	if e != nil {
		return nil, e
	}
	out := obj{}
	for _, id := range v.Stations {
		rec, found := v.saved(id)
		src := "captured"
		if !found {
			rec = records[id]
			src = "saved"
		}
		switch {
		case rec.P.usable():
			out[id] = obj{"status": "priced", "source": src, "summary": rec.P.summary(), "updated_at": rec.Updated}
		case v.Opening[id].After(time.Now()):
			out[id] = obj{"status": "opening"}
		case v.Failed[id] != "":
			out[id] = obj{"status": "failed", "reason": v.Failed[id]}
		default:
			out[id] = obj{"status": "missing"}
		}
	}
	return obj{"stations": out}, nil
}

type audit struct {
	Signature   string  `json:"signature,omitempty"`
	At          string  `json:"at"`
	ID          string  `json:"station_id,omitempty"`
	Station     string  `json:"station,omitempty"`
	Summary     string  `json:"summary,omitempty"`
	Contributor string  `json:"contributor"`
	Kind        string  `json:"kind"`
	Outcome     string  `json:"outcome"`
	Previous    *record `json:"previous,omitempty"`
	By          string  `json:"by,omitempty"`
}

func (s *server) history(n int) ([]audit, error) {
	rows, e := s.db.Query("SELECT entry FROM audit ORDER BY id DESC LIMIT ?", n)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []audit{}
	for rows.Next() {
		var raw string
		var a audit
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(raw), &a); e != nil {
			return nil, e
		}
		list = append(list, a)
	}
	return list, rows.Err()
}
func logAudit(tx *sql.Tx, a audit) error {
	_, e := tx.Exec("INSERT INTO audit(entry) VALUES(?)", enc(a))
	return e
}
func (s *server) review(r *http.Request) (any, error) {
	who, e := identify(r.Header.Get("X-Collector-Key"))
	if e != nil {
		return nil, e
	}
	if who == "" {
		who = contributor(r)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == "GET" {
		list, e := s.history(limit(r, "limit", 200, 1000))
		return obj{"entries": list}, e
	}
	var b submission
	if read(r, &b) != nil || b.Contributor == "" || len(b.Contributor) > 64 {
		return nil, bad("Invalid contributor")
	}
	list, e := s.history(-1)
	if e != nil {
		return nil, e
	}
	records, e := s.rates()
	if e != nil {
		return nil, e
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	n := 0
	for _, a := range list {
		v := records[a.ID]
		if a.Outcome != "accepted" || a.Contributor != b.Contributor || a.Previous == nil || v.Updated != a.At {
			continue
		}
		if e = saveRate(tx, a.ID, *a.Previous); e != nil {
			return nil, e
		}
		records[a.ID] = *a.Previous
		n++
	}
	if e = logAudit(tx, audit{At: stamp(time.Now()), Contributor: b.Contributor, Kind: "revert", By: who, Outcome: fmt.Sprintf("reverted %d", n)}); e != nil {
		return nil, e
	}
	return obj{"ok": true, "restored": n}, tx.Commit()
}
func rangeOf(p *price) (float64, float64) {
	lo, hi := math.Inf(1), 0.
	for _, b := range p.Bands {
		lo = min(lo, b.Price)
		hi = max(hi, b.Price)
	}
	return lo, hi
}
func (s *server) decide(a audit, p *price) (string, error) {
	cap, threshold := int(setting("COMMUNITY_PER_HOUR", 0)), setting("COMMUNITY_CHANGE_THRESHOLD", 0)
	if cap <= 0 && threshold <= 0 {
		return "accepted", nil
	}
	logs, e := s.history(-1)
	if e != nil {
		return "", e
	}
	count := 0
	confirmed := false
	for _, v := range logs {
		if v.Kind != "community" {
			continue
		}
		if v.Outcome == "accepted" && v.Contributor == a.Contributor && v.At > stamp(time.Now().Add(-time.Hour)) {
			count++
		}
		if v.ID == a.ID && v.Outcome == "pending" && v.Contributor != a.Contributor && v.At > a.Previous.Updated && v.Signature == a.Signature {
			confirmed = true
		}
	}
	if cap > 0 && count >= cap {
		return "rate_limited", nil
	}
	if threshold > 0 && !confirmed && a.Previous.P.usable() {
		lo, hi := rangeOf(a.Previous.P)
		l, h := rangeOf(p)
		if math.Abs(lo-l) > threshold*lo || math.Abs(hi-h) > threshold*hi {
			return "pending", nil
		}
	}
	return "accepted", nil
}
func locate(b submission, sites []site, allowed []string) (site, error) {
	valid := func(id string) bool { return allowed == nil || slices.Contains(allowed, id) }
	byID := map[string]int{}
	for i, c := range sites {
		byID[c.ID] = i
	}
	id := b.ID
	if id == "" {
		for _, raw := range []string{b.Page, b.Request} {
			u, e := url.Parse(raw)
			if e != nil {
				continue
			}
			for _, vs := range u.Query() {
				for _, v := range vs {
					if _, ok := byID[v]; ok && valid(v) {
						id = v
						break
					}
				}
			}
			if id != "" {
				break
			}
		}
	}
	if len(b.Payload) > 65536 {
		return site{}, bad("Payload too large")
	}
	dec := json.NewDecoder(strings.NewReader(string(b.Payload)))
	for {
		t, e := dec.Token()
		if e != nil {
			break
		}
		if v, ok := t.(string); ok {
			if _, known := byID[v]; known {
				if id == "" && valid(v) {
					id = v
				}
				if id != v {
					return site{}, bad("Data belongs to another station")
				}
			}
		}
	}
	i, ok := byID[id]
	if !ok || !valid(id) {
		return site{}, notFound("Unknown station")
	}
	return sites[i], nil
}
func (s *server) collect(r *http.Request) (any, error) {
	action := r.PathValue("action")
	key := r.PathValue("session")
	who, e := identify(r.Header.Get("X-Collector-Key"))
	if e != nil && key == "" {
		return nil, e
	}
	named := who != ""
	if !named {
		who = contributor(r)
	}
	if action == "blocked" {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.paused = time.Now().Add(time.Duration(setting("COLLECTOR_PAUSE_MINUTES", 30)*60) * time.Second)
		return obj{"ok": true, "paused_until": stamp(s.paused)}, nil
	}
	var b submission
	if read(r, &b) != nil {
		return nil, bad("Invalid submission")
	}
	if id := r.PathValue("station"); id != "" {
		if !enabled("ALLOW_SHARED_MANUAL_PRICES", false) {
			return nil, issue{403, "Shared manual prices are disabled"}
		}
		b.ID = id
		action = "manual"
	}
	if key == "" && action != "price" && action != "skip" && action != "manual" {
		return nil, notFound("Unknown action")
	}
	sites, e := s.catalog(r.Context())
	if e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var v session
	if key != "" {
		var ok bool
		v, ok = s.session(key)
		if !ok || len(v.Stations) == 0 {
			return nil, notFound("Planner session expired")
		}
	}
	c, e := locate(b, sites, v.Stations)
	if e != nil {
		return nil, e
	}
	id := c.ID
	records, e := s.rates()
	if e != nil {
		return nil, e
	}
	old := records[id]
	at := stamp(time.Now())
	kind, source := "key", "collector:"+who
	var p *price
	switch action {
	case "skip":
		delete(s.leases, id)
		if old.P.usable() {
			return obj{"ok": true}, nil
		}
		p = &price{Kind: "unknown", Note: "Skipped by collector", At: at}
		source = "skip"
	case "manual":
		if b.Rate < .01 || b.Rate > 2 {
			return nil, bad("Invalid manual price")
		}
		p = flat(b.Rate, "User-entered planning price; not verified by Tesla")
		p.At = at
		source = "manual"
	default:
		if key != "" {
			delete(v.Opening, id)
			if b.Failed != "" || len(b.Payload) == 0 {
				v.Failed[id] = b.Failed
				if b.Failed == "" {
					v.Failed[id] = "No price came back"
				}
				return obj{"ok": false, "station_name": c.Name}, s.put("price_session", key, v)
			}
		}
		p, e = parsePrice(b.Payload, c.link())
		if e != nil {
			if key != "" {
				v.Failed[id] = e.Error()
				s.put("price_session", key, v)
			}
			return nil, e
		}
		if key != "" {
			kind = "community"
			source = "community:" + who
			delete(v.Failed, id)
			v.Captured[id] = [2]json.RawMessage{json.RawMessage(enc(at)), json.RawMessage(enc(p))}
			if e = s.put("price_session", key, v); e != nil {
				return nil, e
			}
			if named || !enabled("COMMUNITY_PRICES", true) {
				return obj{"ok": true, "shared": "skipped", "station_name": c.Name, "summary": p.summary()}, nil
			}
		}
	}
	a := audit{At: at, ID: id, Station: c.Name, Contributor: who, Kind: kind, Outcome: "accepted", Previous: &old}
	if p.usable() {
		a.Summary = p.summary()
		a.Signature = hash(enc(p.Bands))
	}
	if key != "" {
		a.Outcome, e = s.decide(a, p)
		if e != nil {
			return nil, e
		}
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if a.Outcome == "accepted" {
		if e = saveRate(tx, id, record{c.Name, p, at, source}); e != nil {
			return nil, e
		}
	}
	if kind == "community" || action == "price" {
		if e = logAudit(tx, a); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if action == "price" {
		delete(s.leases, id)
		s.saved++
		go forward(b)
	}
	return obj{"ok": true, "shared": a.Outcome, "station_id": id, "station_name": c.Name, "summary": a.Summary, "kind": p.Kind, "pricing": p}, nil
}
func (c site) link() string {
	return "https://www.tesla.com/findus/location/supercharger/" + url.PathEscape(c.ID)
}
