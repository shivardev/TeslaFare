package main

import (
	"context"
	"encoding/json"
	"github.com/dop251/goja"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// The SPA runs this program locally. Only legacy clients and worker failures
// enter this path. Run one bounded fallback at a time on the Pi.
type engine struct {
	program *goja.Program
	busy    chan struct{}
	mu      sync.Mutex
	keys    []string
	inputs  map[string]string
}

func (e *engine) remember(id, payload string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inputs == nil {
		e.inputs = map[string]string{}
	}
	if i := slices.Index(e.keys, id); i >= 0 {
		e.keys = slices.Delete(e.keys, i, i+1)
	}
	e.keys = append(e.keys, id)
	e.inputs[id] = payload
	if len(e.keys) > 20 {
		delete(e.inputs, e.keys[0])
		e.keys = e.keys[1:]
	}
}
func (s *server) loadOptimizer(helper string) error {
	dir := filepath.Dir(helper)
	b, err := os.ReadFile(filepath.Join(dir, "optimizer.js"))
	if err != nil {
		return err
	}
	script := `const module={exports:{}};
 const Intl={DateTimeFormat:function(lang,opt){this.formatToParts=ms=>clock(opt.timeZone,ms)}};` + string(b)
	s.engine.busy = make(chan struct{}, 1)
	s.engine.program, err = goja.Compile("optimizer.js", script, false)
	return err
}
func (s *server) legacy(r *http.Request) (any, error) {
	e := &s.engine
	select {
	case e.busy <- struct{}{}:
		defer func() { <-e.busy }()
	default:
		return nil, issue{503, "Server planner busy"}
	}
	id := r.PathValue("id")
	var trip obj
	expression := "optimize(input,()=>{})"
	var body struct {
		Plan obj
		ID   string `json:"station_id"`
	}
	if id == "" {
		data, err := s.prepare(r)
		if err != nil {
			return nil, err
		}
		trip = data.(obj)["trip"].(obj)
		id = trip["trip_id"].(string)
	} else {
		if read(r, &body) != nil || body.Plan == nil {
			return nil, bad("Invalid plan")
		}
		if strings.HasSuffix(r.URL.Path, "/explain") {
			expression = "({chargers:explain(input,request.Plan)})"
		} else {
			if body.ID == "" {
				return nil, bad("Missing required station")
			}
			expression = "({plans:search(input,request.Plan.departure_time,request.station_id)})"
		}
	}
	e.mu.Lock()
	raw := e.inputs[id]
	e.mu.Unlock()
	if raw == "" {
		return nil, notFound("Plan the trip again to compare chargers.")
	}
	vm := goja.New()
	timer := time.AfterFunc(90*time.Second, func() { vm.Interrupt("timeout") })
	defer timer.Stop()
	cancel := context.AfterFunc(r.Context(), func() { vm.Interrupt("cancelled") })
	defer cancel()
	zones := map[string]*time.Location{}
	vm.Set("clock", func(zone string, ms float64) []map[string]string {
		loc := zones[zone]
		if loc == nil {
			loc, _ = time.LoadLocation(zone)
			if loc == nil {
				loc = time.UTC
			}
			zones[zone] = loc
		}
		t := time.UnixMilli(int64(ms)).In(loc)
		return []map[string]string{{"type": "hour", "value": t.Format("15")}, {"type": "minute", "value": t.Format("04")}, {"type": "weekday", "value": t.Format("Mon")}}
	})
	vm.Set("inputJSON", raw)
	vm.Set("requestJSON", enc(body))
	if _, err := vm.RunProgram(e.program); err != nil {
		return nil, err
	}
	value, err := vm.RunString("const input=JSON.parse(inputJSON),request=JSON.parse(requestJSON); input.cfg.quick_only=true; JSON.stringify(" + expression + ")")
	if err != nil {
		return nil, err
	}
	var result obj
	if err = json.Unmarshal([]byte(value.String()), &result); err != nil {
		return nil, err
	}
	if result["chargers"] != nil {
		return result, nil
	}
	plans := result["plans"].([]any)
	if trip == nil {
		if len(plans) == 0 {
			return obj{"feasible": false, "plan": nil}, nil
		}
		plans = plans[:1]
	}
	for _, item := range plans {
		p := item.(obj)
		req := r.Clone(r.Context())
		req.SetPathValue("id", id)
		req.Body = io.NopCloser(strings.NewReader(enc(obj{"indices": p["indices"]})))
		road, err := s.geometry(req)
		if err != nil {
			return nil, err
		}
		p["route_geometry"] = road.(obj)["geometry"]
		delete(p, "indices")
	}
	if trip == nil {
		p := plans[0].(obj)
		p["category"] = "WHAT IF"
		oldCost, _ := body.Plan["charging_cost"].(float64)
		oldMinutes, _ := body.Plan["total_minutes"].(float64)
		return obj{"plan": p, "feasible": true, "cost_delta": math.Round((p["charging_cost"].(float64)-oldCost)*100) / 100, "minutes_delta": math.Round((p["total_minutes"].(float64)-oldMinutes)*10) / 10}, nil
	}
	options := result["departure_options"].([]any)
	for _, item := range options {
		delete(item.(obj), "indices")
	}
	trip["plans"] = plans
	trip["departure_options"] = options
	var metadata struct{ Replay obj }
	if json.Unmarshal([]byte(raw), &metadata) == nil && metadata.Replay != nil && len(options) > 0 {
		trip["replay_validation"] = replayComparison(metadata.Replay, options)
	}
	if len(plans) == 0 {
		trip["warnings"] = append(trip["warnings"].([]string), "No feasible plan within the configured reserves and detour limits.")
	}
	return trip, nil
}

func replayComparison(replay obj, options []any) obj {
	target, _ := time.Parse(time.RFC3339, replay["departure"].(string))
	closest := options[0].(obj)
	delta := time.Duration(math.MaxInt64)
	for _, item := range options {
		p := item.(obj)
		t, _ := time.Parse(time.RFC3339, p["departure_time"].(string))
		if d := t.Sub(target).Abs(); d < delta {
			delta = d
			closest = p
		}
	}
	actual, modeled, ids, chosen := []string{}, []string{}, []string{}, []string{}
	unique := map[string]bool{}
	for _, item := range replay["stations"].([]any) {
		row := item.([]any)
		actual = append(actual, row[1].(string))
		ids = append(ids, row[0].(string))
	}
	for _, item := range closest["stops"].([]any) {
		row := item.(obj)
		id := row["station_id"].(string)
		chosen = append(chosen, id)
		modeled = append(modeled, row["station_name"].(string))
		if slices.Contains(ids, id) {
			unique[id] = true
		}
	}
	return obj{"label": replay["label"], "actual_cost": replay["actual_cost"], "actual_kwh": replay["actual_kwh"], "actual_stations": actual, "modeled_cost": closest["charging_cost"], "modeled_kwh": closest["kwh_purchased"], "modeled_stations": modeled, "modeled_departure": closest["departure_time"], "cost_delta": math.Round((closest["charging_cost"].(float64)-replay["actual_cost"].(float64))*100) / 100, "kwh_delta": math.Round((closest["kwh_purchased"].(float64)-replay["actual_kwh"].(float64))*100) / 100, "exact_station_sequence": slices.Equal(ids, chosen), "matched_station_count": len(unique)}
}
