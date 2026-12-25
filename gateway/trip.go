package main

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type stop struct {
	Location string
	Dwell    float64 `json:"dwell_minutes"`
}
type tripRequest struct {
	PreferMargin *bool    `json:"prefer_margin"`
	Priors       []string `json:"prior_price_sessions"`
	Prior        string   `json:"prior_price_session"`

	Setup  *int     `json:"setup_minutes"`
	Saving *float64 `json:"min_stop_saving"`

	Now       bool    `json:"leave_now"`
	Observed  float64 `json:"observed_wh_per_mile"`
	Remaining float64 `json:"remaining_miles"`

	From       string `json:"from_location"`
	To         string `json:"to_location"`
	Stops      []stop
	Start      float64                    `json:"starting_soc"`
	Reserve    float64                    `json:"min_charger_soc"`
	Finish     float64                    `json:"destination_soc"`
	Car        string                     `json:"vehicle_profile_id"`
	Battery    float64                    `json:"custom_battery_usable_kwh"`
	Efficiency float64                    `json:"custom_highway_wh_per_mile"`
	Peak       float64                    `json:"custom_peak_charge_kw"`
	Replay     string                     `json:"replay_scenario"`
	Departure  string                     `json:"desired_departure_time"`
	Window     int                        `json:"departure_window_hours"`
	Fallback   *float64                   `json:"fallback_price_per_kwh"`
	Overrides  map[string]float64         `json:"price_overrides"`
	Captured   map[string]json.RawMessage `json:"captured_prices"`
	Excluded   []string                   `json:"excluded_station_ids"`
	ID         string                     `json:"progress_id"`
	Session    string                     `json:"price_session"`
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9_-]{8,80}$`)
var sessionPattern = regexp.MustCompile(`^[A-Za-z0-9_]{8,64}$`)

func (q *tripRequest) vehicle() (car, error) {
	c, err := q.baseVehicle()
	if err != nil {
		return c, err
	}
	if (q.Setup != nil && (*q.Setup < 0 || *q.Setup > 60)) || (q.Saving != nil && (*q.Saving < 0 || *q.Saving > 100)) || (q.Observed != 0 && (q.Observed < 100 || q.Observed > 1000)) || q.Remaining < 0 || q.Remaining > 1000 || (q.Remaining > 0 && q.Remaining < 1) || (q.Replay != "" && (q.Now || q.Observed != 0)) || (!q.Now && q.Remaining != 0) {
		return car{}, bad("Check current battery, miles and consumption")
	}
	if q.Observed != 0 {
		c.Efficiency = q.Observed
	}
	if q.Remaining > 0 {
		c.Efficiency = max(c.Efficiency, c.Battery*q.Start*10/q.Remaining)
	}
	return c, nil
}
func (q *tripRequest) baseVehicle() (car, error) {
	var empty car
	if len(q.Priors) > 8 || len(q.Stops) > 8 || q.Start < 1 || q.Start > 100 || q.Reserve < 0 || q.Reserve > 50 || q.Finish < 0 || q.Finish > 50 || (!q.Now && (q.Window < 2 || q.Window > 24)) || len(q.Overrides) > 200 || len(q.Captured) > 60 || len(q.Excluded) > 100 || !identifier.MatchString(q.ID) || (q.Session != "" && !sessionPattern.MatchString(q.Session)) {
		return empty, bad("Invalid trip settings")
	}
	for _, v := range q.Stops {
		if v.Dwell < 0 || v.Dwell > 1440 {
			return empty, bad("Invalid stop duration")
		}
	}
	for _, v := range q.Overrides {
		if v < .01 || v > 2 {
			return empty, bad("Invalid price override")
		}
	}
	if q.Fallback != nil && (*q.Fallback < .01 || *q.Fallback > 2) {
		return empty, bad("Invalid fallback price")
	}
	if q.Car != "custom" {
		c, ok := config.Cars[q.Car]
		if !ok {
			return empty, bad("Unknown vehicle")
		}
		return c, nil
	}
	if q.Battery < 20 || q.Battery > 200 || q.Efficiency < 100 || q.Efficiency > 1000 || q.Peak < 20 || q.Peak > 400 {
		return empty, bad("Invalid custom vehicle")
	}
	c := car{ID: "custom", Label: "Custom vehicle", Battery: q.Battery, Efficiency: q.Efficiency}
	for _, v := range config.Curve {
		v[2] = math.RoundToEven(v[2]*q.Peak/240*10) / 10
		c.Curve = append(c.Curve, v)
	}
	return c, nil
}
func (q tripRequest) times(zone string) ([]string, error) { return q.timesAt(zone, time.Now()) }
func (q tripRequest) timesAt(zone string, now time.Time) ([]string, error) {
	loc, e := time.LoadLocation(zone)
	if e != nil {
		loc = time.UTC
	}
	start := now.In(loc)
	if q.Now {
		return []string{start.Format(time.RFC3339)}, nil
	}
	var preferred time.Time
	hours := int(setting("DEPARTURE_SEARCH_HOURS", 24))
	if q.Departure != "" {
		t, e := time.ParseInLocation("2006-01-02T15:04", q.Departure, loc)
		if e != nil {
			t, e = time.ParseInLocation("2006-01-02T15:04:05", q.Departure, loc)
		}
		if e != nil {
			t, e = time.Parse(time.RFC3339, q.Departure)
		}
		if e != nil {
			return nil, bad("Invalid departure")
		}
		preferred = t.In(loc)
		if q.Replay == "" && preferred.Before(now) {
			return nil, bad("Choose a future departure or use Leave now.")
		}
		hours = q.Window
		start = t.In(loc).Add(-time.Duration(hours) * 30 * time.Minute)
	}
	step := max(1, int(setting("DEPARTURE_INTERVAL_MINUTES", 30)))
	rounded := start.Truncate(time.Minute).Add(-time.Duration(start.Minute()%step) * time.Minute)
	if rounded.Before(start) {
		rounded = rounded.Add(time.Duration(step) * time.Minute)
	}
	times := []string{}
	for i := 0; i <= hours*60; i += step {
		candidate := rounded.Add(time.Duration(i) * time.Minute)
		if q.Replay != "" || !candidate.Before(now) {
			times = append(times, candidate.Format(time.RFC3339))
		}
	}
	if !preferred.IsZero() && q.Replay == "" && !slices.Contains(times, preferred.Format(time.RFC3339)) {
		times = append(times, preferred.Format(time.RFC3339))
		sort.Slice(times, func(i, j int) bool {
			a, _ := time.Parse(time.RFC3339, times[i])
			b, _ := time.Parse(time.RFC3339, times[j])
			return a.Before(b)
		})
	}
	return times, nil
}

type job struct {
	State obj
	At    time.Time
}

func (s *server) progress(r *http.Request) (any, error) {
	if r.Method == "POST" {
		return obj{"ok": false}, nil
	}
	if v, ok := s.jobs.Load(r.PathValue("id")); ok {
		return v.(job).State, nil
	}
	return obj{"stage": "starting", "message": "Starting trip calculation"}, nil
}
func (s *server) geometry(r *http.Request) (any, error) {
	var b struct{ Indices []int }
	if read(r, &b) != nil || len(b.Indices) > 256 {
		return nil, bad("Invalid stops")
	}
	var points []point
	if !s.get("native_points", r.PathValue("id"), day, &points) || len(points) < 2 {
		return nil, notFound("Trip expired")
	}
	last := 0
	line := [][2]float64{}
	for _, i := range append(b.Indices, len(points)-1) {
		if i <= last || i >= len(points) {
			return nil, bad("Invalid stop order")
		}
		leg, e := s.route(r.Context(), points[last], points[i], false)
		if e != nil {
			return nil, e
		}
		if len(line) > 0 && len(leg.Line) > 0 {
			leg.Line = leg.Line[1:]
		}
		line = append(line, leg.Line...)
		last = i
	}
	return obj{"geometry": line}, nil
}
func (s *server) register(q tripRequest, stations []candidate) (session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, existing := s.session(q.Session)
	// Keep browser sessions independent and copy only matching stations.
	// A copied rate retains its original timestamp, even across A → B → A.
	if !existing && q.Session != "" {
		wanted := map[string]bool{}
		for _, c := range stations {
			wanted[c.ID] = true
		}
		newest := map[string]time.Time{}
		now := time.Now()
		for _, key := range append(q.Priors, q.Prior) {
			if !sessionPattern.MatchString(key) || key == q.Session {
				continue
			}
			prior, ok := s.session(key)
			if !ok {
				continue
			}
			for id, data := range prior.Captured {
				if !wanted[id] {
					continue
				}
				rec, ok := prior.saved(id)
				if !ok {
					continue
				}
				at, err := time.Parse(time.RFC3339Nano, rec.Updated)
				if err == nil && !at.After(now) && now.Sub(at) < day && at.After(newest[id]) {
					newest[id] = at
					v.Captured[id] = data
				}
			}
		}
	}
	v.Stations = []string{}
	for _, c := range stations {
		v.Stations = append(v.Stations, c.ID)
		if slices.Contains(q.Excluded, c.ID) {
			continue
		}
		if i := slices.Index(s.recent, c.ID); i >= 0 {
			s.recent = slices.Delete(s.recent, i, i+1)
		}
		s.recent = append(s.recent, c.ID)
	}
	if len(s.recent) > 1000 {
		s.recent = s.recent[len(s.recent)-1000:]
	}
	if q.Session != "" {
		return v, s.put("price_session", q.Session, v)
	}
	return v, nil
}
func (s *server) prepare(r *http.Request) (result any, err error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return nil, issue{503, "Planner busy. Try again shortly."}
	}
	ctx := r.Context()
	fallback := .40
	q := tripRequest{Car: "model_y_standard_2026", Start: 100, Reserve: 10, Finish: 10, Window: 12, Peak: 250, Fallback: &fallback, ID: uuid.NewString()}
	if read(r, &q) != nil {
		return nil, bad("Invalid trip request")
	}
	car, e := q.vehicle()
	if e != nil {
		return nil, e
	}
	replay := config.Replays[q.Replay]
	if q.Replay != "" {
		if replay == nil {
			return nil, bad("Unknown replay")
		}
		q.Stops = nil
	}
	s.jobs.Range(func(k, v any) bool {
		if time.Since(v.(job).At) > 10*time.Minute {
			s.jobs.Delete(k)
		}
		return true
	})
	report := func(stage, msg string) {
		s.jobs.Store(q.ID, job{obj{"stage": stage, "message": msg, "complete": stage == "optimizing" || stage == "error"}, time.Now()})
	}
	defer func() {
		if err != nil {
			report("error", "Could not prepare route")
		}
	}()
	report("geocoding", "Resolving origin, stops and destination")
	names := []string{q.From}
	for _, v := range q.Stops {
		names = append(names, v.Location)
	}
	names = append(names, q.To)
	places := []place{}
	for _, name := range names {
		p, e := s.geocode(ctx, name)
		if e != nil {
			return nil, e
		}
		places = append(places, p)
	}
	report("routing", "Calculating driving distances")
	legs := []road{}
	base := road{}
	for i := 1; i < len(places); i++ {
		v, e := s.route(ctx, places[i-1].Point, places[i].Point, len(places) == 2)
		if e != nil {
			return nil, e
		}
		legs = append(legs, v)
		base.Line = append(base.Line, v.Line...)
		base.Minutes += v.Minutes
		base.Miles += v.Miles
	}
	report("chargers", "Finding Superchargers along the route")
	sites, e := s.catalog(ctx)
	if e != nil {
		return nil, e
	}
	all := []candidate{}
	best := map[string]candidate{}
	for i, leg := range legs {
		limit := int(setting("MAX_CANDIDATE_CHARGERS", 24))
		if len(legs) > 1 {
			limit = max(8, int(math.RoundToEven(float64(limit)*leg.Miles/max(base.Miles, .01))))
		}
		for _, c := range corridor(sites, leg, i, limit, setting("CORRIDOR_MILES", 50)) {
			all = append(all, c)
			if existing, ok := best[c.ID]; !ok || existing.Distance > c.Distance {
				best[c.ID] = c
			}
		}
	}
	unique := []candidate{}
	for _, c := range all {
		if best[c.ID] == c {
			unique = append(unique, c)
		}
	}
	report("pricing", "Checking saved and captured prices")
	sess, e := s.register(q, unique)
	if e != nil {
		return nil, e
	}
	records, e := s.rates()
	if e != nil {
		return nil, e
	}
	historical := map[string]float64{}
	if replay != nil {
		for _, entry := range replay["stations"].([]any) {
			fields := entry.([]any)
			historical[fields[0].(string)] = fields[2].(float64)
		}
	}
	versions := obj{}
	prices := map[string]*price{}
	states := map[string]string{}
	zones := map[string]string{}
	verified, unknown, estimated, missingZone := 0, 0, 0, 0
	for _, c := range unique {
		id := c.ID
		rec := records[id]
		state := "verified"
		if cap, ok := sess.saved(id); ok {
			rec = cap
			state = "captured"
			if rec.P.At == "" {
				rec.P.At = rec.Updated
			}
		}
		if rec.P.usable() {
			versions[id] = rec.Updated
		}
		if slices.Contains(q.Excluded, id) {
			states[id] = "unknown"
			continue
		}
		p := rec.P
		if rec.Source == "manual" || (p != nil && strings.HasPrefix(p.Note, "User-entered")) {
			state = "manual"
		}
		if raw, ok := q.Captured[id]; ok {
			if captured, e := parsePrice(raw, c.link()); e == nil {
				p = captured
				state = "captured"
			}
		}
		if v, ok := q.Overrides[id]; ok {
			p = flat(v, "User-entered planning price")
			state = "manual"
		}
		if v, ok := historical[id]; ok {
			p = flat(v, "Historical observed rate used only for trip replay validation")
			state = "historical"
		}
		if !p.usable() {
			unknown++
			state = "unknown"
			p = nil
			if q.Fallback != nil {
				p = flat(*q.Fallback, "Fallback planning estimate")
				p.Kind = "estimate"
				state = "estimated"
				estimated++
			}
		} else if state != "manual" {
			verified++
		}
		if p != nil {
			z := p.Zone
			if z != "" {
				if _, e := time.LoadLocation(z); e != nil {
					z = ""
				}
			}
			if p.Kind == "time_of_use" && z == "" {
				z = s.zone(ctx, c.P)
				if z == "" {
					missingZone++
				}
			}
			zones[id] = z
		}
		prices[id] = p
		states[id] = state
	}
	report("matrix", "Checking road detours to each usable charger")
	nodes := []obj{{"kind": "origin", "name": "Origin", "id": "origin", "leg": 0, "progress": 0, "coordinate": places[0].Point}}
	points := []point{places[0].Point}
	ends := []int{0}
	for i := range legs {
		for _, c := range all {
			id := c.ID
			p := prices[id]
			if c.Leg != i || p == nil || (p.Kind == "time_of_use" && zones[id] == "") {
				continue
			}
			nodes = append(nodes, obj{"id": id, "name": c.Name, "kind": "charger", "leg": i, "progress": c.Progress, "coordinate": c.P, "charger": obj{"id": id, "location_id": id, "name": c.Name, "coordinate": c.P, "tesla_url": c.link()}, "pricing": p, "timezone": zones[id]})
			points = append(points, c.P)
		}
		end := obj{"kind": "destination", "id": "destination", "name": "Destination", "leg": i, "progress": i + 1, "coordinate": places[i+1].Point}
		if i < len(q.Stops) {
			end["kind"] = "waypoint"
			end["id"] = fmt.Sprintf("waypoint-%d", i)
			end["name"] = q.Stops[i].Location
			end["waypoint_index"] = i
			end["dwell_minutes"] = q.Stops[i].Dwell
		}
		ends = append(ends, len(nodes))
		nodes = append(nodes, end)
		points = append(points, places[i+1].Point)
	}
	var alternatives []site
	if q.Now {
		alternatives = nearestSites(places[0].Point, sites)
		for _, c := range alternatives {
			points = append(points, c.P)
		}
	}
	m, e := s.table(ctx, points)
	if e != nil {
		return nil, e
	}
	keep := []int{}
	detours := map[string]float64{}
	eligible := map[string]bool{}
	selected := []obj{}
	path := []point{}
	for i, n := range nodes {
		if n["kind"] == "charger" {
			leg := n["leg"].(int)
			id := n["id"].(string)
			a, b := m.T[ends[leg]][i], m.T[i][ends[leg+1]]
			if a == nil || b == nil {
				continue
			}
			det := max(0, *a+*b-legs[leg].Minutes) / 2
			if old, ok := detours[id]; !ok || det < old {
				detours[id] = det
			}
			if det > setting("MAX_CHARGER_DETOUR_MINUTES", 15)+1e-6 {
				continue
			}
			eligible[id] = true
		}
		keep = append(keep, i)
		selected = append(selected, n)
		path = append(path, points[i])
	}
	subset := func(in [][]*float64) [][]*float64 {
		out := make([][]*float64, len(keep))
		for i, a := range keep {
			for _, b := range keep {
				out[i] = append(out[i], in[a][b])
			}
		}
		return out
	}
	nearby := []obj{}
	dropped := 0
	for _, c := range unique {
		id := c.ID
		excluded := slices.Contains(q.Excluded, id)
		var reason, det any
		if d, ok := detours[id]; ok {
			det = d
		}
		if excluded {
			reason = "Excluded by user"
		} else if prices[id] == nil {
			reason = "Price unavailable"
		} else if prices[id].Kind == "time_of_use" && zones[id] == "" {
			reason = "Local timezone unavailable for time-of-use pricing"
		} else if !eligible[id] {
			reason = "Road detour exceeds the configured limit or could not be routed"
			dropped++
		}
		nearby = append(nearby, obj{"station_id": id, "station_name": c.Name, "address": c.Address, "coordinate": c.P, "status": c.Status, "stalls": c.Stalls, "power_kw": c.Power, "tesla_url": c.link(), "route_progress": c.Progress, "corridor_distance_miles": c.Distance, "detour_minutes": det, "pricing_status": states[id], "pricing": prices[id], "eligible": eligible[id], "exclusion_reason": reason, "user_excluded": excluded})
	}
	sort.SliceStable(nearby, func(i, j int) bool {
		return nearby[i]["route_progress"].(float64) < nearby[j]["route_progress"].(float64)
	})
	zone := s.zone(ctx, places[0].Point)
	departures, e := q.times(zone)
	if e != nil {
		return nil, e
	}
	warnings := []string{}
	if estimated > 0 {
		warnings = append(warnings, fmt.Sprintf("%d stations use your $%.2f/kWh planning estimate.", estimated, *q.Fallback))
	} else if unknown > 0 {
		warnings = append(warnings, fmt.Sprintf("%d stations excluded because their prices are unknown.", unknown))
	}
	if missingZone > 0 {
		warnings = append(warnings, fmt.Sprintf("%d time-of-use stations excluded because their local time zones are unknown.", missingZone))
	}
	if dropped > 0 {
		warnings = append(warnings, fmt.Sprintf("%d stations excluded by the detour limit.", dropped))
	}
	if zone == "" {
		warnings = append(warnings, "Origin timezone unavailable. Using UTC.")
	}
	if e = s.put("native_points", q.ID, path); e != nil {
		return nil, e
	}
	peak := 0.
	for _, v := range car.Curve {
		peak = max(peak, v[2])
	}
	vehicle := obj{"profile_id": car.ID, "profile_label": car.Label, "peak_charge_kw": peak, "battery_usable_kwh": car.Battery, "highway_wh_per_mile": car.Efficiency, "estimated_highway_range_miles": math.Round(car.Battery*10000/car.Efficiency) / 10, "starting_soc": q.Start, "min_charger_soc": q.Reserve, "destination_soc": q.Finish, "max_preferred_charge_soc": 85}
	trip := obj{"origin_timezone": zone, "trip_id": q.ID, "origin": places[0], "destination": places[len(legs)], "waypoints": places[1:len(legs)], "base_route": base, "candidate_chargers": len(unique), "nearby_chargers": nearby, "charger_cache_entries": len(sites), "pricing_available": verified, "pricing_unknown": unknown, "pricing_estimated": estimated, "departures_tested": len(departures), "plans": []obj{}, "departure_options": []obj{}, "replay_validation": nil, "price_versions": versions, "warnings": warnings, "vehicle_assumptions": vehicle}
	if q.Now {
		trip["escape_options"] = escapeOptions(alternatives, m.D[0][len(nodes):], q.Start, car)
	}
	graph := obj{"nodes": selected, "distances_miles": subset(m.D), "durations_minutes": subset(m.T), "base_distance_miles": base.Miles, "base_duration_minutes": base.Minutes}
	cfg := obj{"starting_soc": q.Start, "min_charger_soc": q.Reserve, "destination_soc": q.Finish, "max_preferred_charge_soc": 85, "absolute_max_charge_soc": 100, "max_route_detour_percent": setting("MAX_ROUTE_DETOUR_PERCENT", 15), "max_total_extra_driving_minutes": setting("MAX_TOTAL_EXTRA_DRIVING_MINUTES", 60), "max_states": setting("OPTIMIZER_MAX_STATES", 5000), "results_per_departure": setting("MAX_RESULTS_PER_DEPARTURE", 3)}
	cfg["prefer_margin"] = q.PreferMargin == nil || *q.PreferMargin
	cfg["setup_minutes"] = q.Setup
	cfg["min_stop_saving"] = q.Saving
	cfg["preferred"] = q.Departure
	report("optimizing", "Comparing plans on your device")
	inputs := obj{"graph": graph, "cfg": cfg, "energy": obj{"battery_usable_kwh": car.Battery, "highway_wh_per_mile": car.Efficiency}, "charging": obj{"battery_usable_kwh": car.Battery, "curve_kw": car.Curve}, "departures": departures, "replay": replay}
	s.engine.remember(q.ID, enc(inputs))
	inputs["trip"] = trip
	return inputs, nil
}
