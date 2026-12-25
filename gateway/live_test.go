package main

import (
	"context"
	"testing"
	"time"
)

func TestLiveRoute(t *testing.T) {
	var s server
	p, e := s.geocode(context.Background(), "36.1623, -86.7816")
	if e != nil || p.Point.Lon != -86.7816 {
		t.Fatal(p, e)
	}
	if _, e = s.geocode(context.Background(), "91,1"); e == nil {
		t.Fatal("bad latitude accepted")
	}
	q := tripRequest{Now: true, Start: 50, ID: "testlive01", Car: "custom", Battery: 60, Efficiency: 250, Peak: 170, Observed: 280, Remaining: 100}
	c, e := q.vehicle()
	if e != nil || c.Efficiency != 300 {
		t.Fatal(c, e)
	}
	q.Remaining = 140
	if c, e = q.vehicle(); e != nil || c.Efficiency != 280 {
		t.Fatal(c, e)
	}
	d, e := q.times("America/Chicago")
	if e != nil || len(d) != 1 {
		t.Fatal(d, e)
	}
	at, e := time.Parse(time.RFC3339, d[0])
	if e != nil || time.Since(at) > 2*time.Second || at.After(time.Now()) {
		t.Fatal(at, e)
	}
}
func TestDriverReview(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-12-24T17:44:00-06:00")
	q := tripRequest{Departure: "2026-12-24T19:00", Window: 12, Start: 100, Observed: 280, ID: "review1234", Car: "custom", Battery: 60.5, Efficiency: 250, Peak: 165}
	if c, e := q.vehicle(); e != nil || c.Efficiency != 280 {
		t.Fatal(c, e)
	}
	ds, e := q.timesAt("America/Chicago", now)
	if e != nil || ds[0] != "2026-12-24T18:00:00-06:00" {
		t.Fatal(ds, e)
	}
	q.Departure = "2026-12-24T13:00"
	if _, e = q.timesAt("America/Chicago", now); e == nil {
		t.Fatal("accepted past time")
	}
	q.Replay = "replay"
	if _, e = q.timesAt("America/Chicago", now); e != nil {
		t.Fatal(e)
	}
}
func TestMissedExit(t *testing.T) {
	sites := []site{{Name: "Ahead", P: point{34, -93}}, {Name: "Behind", P: point{34, -92.51}}}
	a, b := 19.1, 34.5
	rows := escapeOptions(nearestSites(point{34, -92.5}, sites), []*float64{&a, &b}, 10, car{Efficiency: 280, Battery: 60.5})
	if rows[0]["name"] != "Behind" || rows[0]["arrival_soc"].(float64) >= 2 || rows[1]["arrival_soc"].(float64) >= 0 {
		t.Fatal(rows)
	}
}
