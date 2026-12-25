package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (*server, http.Handler) {
	t.Helper()
	t.Setenv("CENTRAL_PRICE_URL", "")
	t.Setenv("REQUIRE_COLLECTOR_KEY", "false")
	t.Setenv("COMMUNITY_PRICES", "true")
	s, e := openServer(t.TempDir()+"/test.db", "https://planner.example.org", "https://api.example.org")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.db.Close() })
	s.sites = []site{{ID: "station-a", Name: "A", Country: "USA"}, {ID: "station-b", Name: "B", Country: "USA"}}
	s.expires = time.Now().Add(day)
	return s, handler(s)
}
func call(t *testing.T, h http.Handler, path, body string, code int) obj {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Origin", "https://planner.example.org")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != code {
		t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
	}
	var v obj
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}

const captured = `{"station_id":"station-a","payload":{"data":{"effectivePricebooks":[{"feeType":"CHARGING","vehicleMakeType":"TSLA","uom":"kwh","rateBase":0.39}]}}}`

func TestCaptureShareAndRevert(t *testing.T) {
	s, h := fixture(t)
	id := "session_01"
	if _, e := s.register(tripRequest{Session: id}, []candidate{{site: s.sites[0]}}); e != nil {
		t.Fatal(e)
	}
	base := "/api/price-sessions/" + id
	call(t, h, base+"/opening", `{"station_ids":["station-a"]}`, 200)
	if !strings.Contains(enc(call(t, h, base, "", 200)), "opening") {
		t.Fatal("missing open state")
	}
	call(t, h, base+"/captured", strings.Replace(captured, "0.39", "3.00", 1), 422)
	call(t, h, base+"/captured", strings.Replace(captured, "station-a", "station-b", 1), 404)
	if call(t, h, base+"/captured", captured, 200)["shared"] != "accepted" {
		t.Fatal("not saved")
	}
	if !strings.Contains(enc(call(t, h, base, "", 200)), "$0.39/kWh") {
		t.Fatal("capture not in session")
	}
	if !strings.Contains(enc(call(t, h, "/api/prices/export", "", 200)), "station-a") {
		t.Fatal("not exported")
	}
	a := call(t, h, "/api/collector/audit", "", 200)["entries"].([]any)[0].(obj)
	if call(t, h, "/api/collector/revert", enc(obj{"contributor": a["contributor"]}), 200)["restored"] != float64(1) {
		t.Fatal("undo failed")
	}
	if len(call(t, h, "/api/prices/export", "", 200)["prices"].(obj)) != 0 {
		t.Fatal("price still present")
	}
	if !strings.Contains(enc(call(t, h, base, "", 200)), "captured") {
		t.Fatal("lost private session")
	}
}
func TestCollectorLeasesPauseAndIdentity(t *testing.T) {
	_, h := fixture(t)
	one := call(t, h, "/api/collector/next", "", 200)
	two := call(t, h, "/api/collector/next", "", 200)
	if enc(one["items"]) == enc(two["items"]) {
		t.Fatal("double lease")
	}
	call(t, h, "/api/collector/price", captured, 200)
	call(t, h, "/api/collector/blocked", "{}", 200)
	if call(t, h, "/api/collector/next", "", 200)["paused_until"] == nil {
		t.Fatal("no pause")
	}
	t.Setenv("REQUIRE_COLLECTOR_KEY", "true")
	t.Setenv("COLLECTOR_KEY", "fixture")
	call(t, h, "/api/collector/audit", "", 401)
}
func TestMinuteAndTimeOfUse(t *testing.T) {
	b, e := os.ReadFile("../tests/data/murfreesboro_per_minute.json")
	if e != nil {
		t.Fatal(e)
	}
	p, e := parsePrice(b, "")
	if e != nil || p.Unit != "minute" || p.Bands[0].Rates[3] != 1.37 || p.Congestion != .5 {
		t.Fatal(p, e)
	}
	p, e = parsePrice([]byte(`{"effectivePricebooks":[{"feeType":"CHARGING","vehicleMakeType":"TSLA","uom":"kwh","rateBase":0.31,"isTou":true,"startTime":"23:00","endTime":"05:30","days":"1,2"}]}`), "")
	if e != nil || p.Kind != "time_of_use" || p.Bands[0].End != 330 || p.Bands[0].Days[1] != 2 {
		t.Fatal(p, e)
	}
}
func TestSharePrivacyAndExpiry(t *testing.T) {
	s, h := fixture(t)
	v := call(t, h, "/api/shared-trips", `{"trip":{"origin":{},"plans":[]},"selected_plan":{"departure_time":"2026-01-01T00:00:00Z"},"request":{"from_location":"home","price_session":"secret"}}`, 201)
	path := "/api/shared-trips/" + v["id"].(string)
	saved := enc(call(t, h, path, "", 200))
	if strings.Contains(saved, "secret") || strings.Contains(saved, "home") || !strings.Contains(saved, "Private start") {
		t.Fatal("wrong data in share")
	}
	s.db.Exec("UPDATE trip_shares SET expires_at='2000'")
	call(t, h, path, "", 404)
}
func TestIsolatedSeed(t *testing.T) {
	s, _ := fixture(t)
	if e := s.importRates(strings.NewReader(`{"prices":{"a":{"pricing":{"kind":"flat","bands":[{"price_per_kwh":0.39}]}}}}`), true); e != nil {
		t.Fatal(e)
	}
	if e := s.importRates(strings.NewReader(`{"prices":{"b":{"pricing":`), false); e == nil {
		t.Fatal("invalid seed accepted")
	}
	rs, e := s.rates()
	if e != nil || len(rs) != 1 || rs["a"].P.Bands[0].Price != .39 {
		t.Fatal("corrupt seed")
	}
}

func TestCentralPreservesManualAndRejectsPartialImport(t *testing.T) {
	s, h := fixture(t)
	t.Setenv("ALLOW_SHARED_MANUAL_PRICES", "true")
	call(t, h, "/api/chargers/station-a/manual-price", `{"price_per_kwh":0.22}`, 200)
	if err := s.importRates(strings.NewReader(`{"prices":{"station-a":{"pricing_updated_at":"2099-01-01","pricing":{"kind":"flat","bands":[{"price_per_kwh":0.47}]}}}}`), false); err != nil {
		t.Fatal(err)
	}
	rates, _ := s.rates()
	if rates["station-a"].P.Bands[0].Price != .22 {
		t.Fatal("Manual price overwritten")
	}
	if len(call(t, h, "/api/prices/export", "", 200)["prices"].(obj)) > 0 {
		t.Fatal("Shared manual price")
	}
}
func TestHelperTarget(t *testing.T) {
	s, h := fixture(t)
	s.helper = "__FRONTEND__ __HOST__ __SERVER__ '__KEY__'"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/collector.user.js", nil))
	if !strings.Contains(w.Body.String(), "https://planner.example.org api.example.org https://api.example.org") {
		t.Fatal("helper targets")
	}
}
func TestWaypointOrderAndCoverage(t *testing.T) {
	c := corridor([]site{{ID: "x", P: point{1, 1}}, {ID: "y", P: point{1, 2}}, {ID: "far", P: point{70, 60}}}, road{Line: [][2]float64{{0, 1}, {3, 1}}}, 1, 2, 50)
	if len(c) != 2 || c[0].ID != "x" || c[1].ID != "y" || c[0].Progress < 1 || c[1].Progress >= 2 {
		t.Fatal("wrong stations")
	}
}
func TestRedactHome(t *testing.T) {
	_, h := fixture(t)
	v := call(t, h, "/api/shared-trips", `{"trip":{"origin":{"query":"123 Private Rd","label":"123 Private Rd, Nashville, TN, 37201","coordinate":{"lat":36.1234}},"plans":[{"route_geometry":[[0,36.1234]]}],"base_route":{"geometry":[[0,36.1234]]},"trip_id":"sensitive"},"selected_plan":{"departure_time":"2026-12-24T00:00:00Z","route_geometry":[[0,36.1234]]},"request":{"from_location":"123 Private Rd","price_session":"secret"}}`, 201)
	body := enc(call(t, h, "/api/shared-trips/"+v["id"].(string), "", 200))
	for _, key := range []string{"Private Rd", "36.1234", "secret", "sensitive"} {
		if strings.Contains(body, key) {
			t.Fatal(key)
		}
	}
	if !strings.Contains(body, "Nashville") {
		t.Fatal(body)
	}
}
func TestRecentPriceCarryover(t *testing.T) {
	s, _ := fixture(t)
	v, _ := s.session("oldsession")
	for id, age := range map[string]time.Duration{"fresh": 15 * time.Minute, "old": 25 * time.Hour, "other": time.Minute} {
		v.Captured[id] = [2]json.RawMessage{json.RawMessage(enc(stamp(time.Now().Add(-age)))), json.RawMessage(enc(flat(.27, "test")))}
	}
	if e := s.put("price_session", "oldsession", v); e != nil {
		t.Fatal(e)
	}
	next, e := s.register(tripRequest{Session: "newsession", Prior: "oldsession"}, []candidate{{site: site{ID: "fresh"}}, {site: site{ID: "old"}}})
	if e != nil || len(next.Captured) != 1 || next.Captured["fresh"][0] == nil {
		t.Fatal(next, e)
	}
}

func TestDisjointPriceSessionsABA(t *testing.T) {
	s, _ := fixture(t)
	trip := func(id, station string, prior ...string) session {
		v, err := s.register(tripRequest{Session: id, Priors: prior}, []candidate{{site: site{ID: station}}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	capture := func(key string, v session, id string, rate float64, age time.Duration) string {
		when := stamp(time.Now().Add(-age))
		v.Captured[id] = [2]json.RawMessage{json.RawMessage(enc(when)), json.RawMessage(enc(flat(rate, "test")))}
		if err := s.put("price_session", key, v); err != nil {
			t.Fatal(err)
		}
		return when
	}
	a := trip("routeA001", "A")
	when := capture("routeA001", a, "A", .27, 12*time.Minute)
	b := trip("routeB001", "B", "routeA001")
	if len(b.Captured) != 0 {
		t.Fatal("unrelated price leaked into B")
	}
	capture("routeB001", b, "B", .40, time.Minute)
	again := trip("routeA002", "A", "routeB001", "routeA001")
	rec, ok := again.saved("A")
	if !ok || rec.Updated != when || rec.P.Bands[0].Price != .27 || len(again.Captured) != 1 {
		t.Fatalf("failed to recover original A price: %+v", rec)
	}
	capture("routeA002", again, "A", .31, time.Minute)
	latest := trip("routeA003", "A", "routeA001", "routeA002")
	if rec, ok := latest.saved("A"); !ok || rec.P.Bands[0].Price != .31 {
		t.Fatal("older price replaced newer capture")
	}
	isolated := trip("routeA004", "A")
	if len(isolated.Captured) != 0 {
		t.Fatal("unexpected cross-browser reuse")
	}
}
