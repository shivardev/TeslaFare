package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

type point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}
type place struct {
	Query string `json:"query"`
	Label string `json:"label"`
	Point point  `json:"coordinate"`
}
type site struct {
	ID, Name, Address, Country, Status string
	P                                  point
	Power, Stalls                      int
}
type candidate struct {
	site
	Distance, Progress float64
	Leg                int
}
type road struct {
	Miles   float64      `json:"distance_miles"`
	Minutes float64      `json:"duration_minutes"`
	Line    [][2]float64 `json:"geometry"`
}
type matrix struct {
	D [][]*float64 `json:"distances_miles"`
	T [][]*float64 `json:"durations_minutes"`
}

var client = &http.Client{Timeout: 32 * time.Second}

func fetch(ctx context.Context, target string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "TeslaFare/1.0 (github.com/shivardev/TeslaFare)")
	res, err := client.Do(req)
	if err != nil {
		return nil, issue{502, "Provider unavailable: " + req.URL.Hostname()}
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, issue{502, "Provider error: " + req.URL.Hostname()}
	}
	return res.Body, nil
}
func request(ctx context.Context, target string, out any) error {
	b, e := fetch(ctx, target)
	if e != nil {
		return e
	}
	defer b.Close()
	if json.NewDecoder(io.LimitReader(b, 24<<20)).Decode(out) != nil {
		return issue{502, "Invalid provider response"}
	}
	return nil
}

const day = 24 * time.Hour

func (s *server) catalog(ctx context.Context) ([]site, error) {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if time.Now().Before(s.expires) {
		return s.sites, nil
	}
	var rows []site
	if !s.get("native", "sites", day, &rows) {
		body, e := fetch(ctx, env("SUPERCHARGE_INFO_URL", "https://supercharge.info/service/supercharge/allSites"))
		if e != nil {
			if s.get("native", "sites", 30*day, &rows) {
				return rows, nil
			}
			return nil, e
		}
		defer body.Close()
		d := json.NewDecoder(io.LimitReader(body, 32<<20))
		if tok, _ := d.Token(); tok != json.Delim('[') {
			return nil, bad("Invalid charger catalog")
		}
		for d.More() {
			var v struct {
				LocationID, Name, Status string
				GPS                      struct{ Latitude, Longitude *float64 }
				Address                  struct {
					Street, City, State, Country string
					Zip                          any
				}
				StallCount, PowerKilowatt int
			}
			if e = d.Decode(&v); e != nil {
				return nil, e
			}
			if v.LocationID == "" || v.GPS.Latitude == nil || v.GPS.Longitude == nil || (!strings.HasPrefix(v.Status, "OPEN") && v.Status != "EXPANDING") {
				continue
			}
			a := v.Address
			parts := []string{}
			for _, p := range []string{a.Street, a.City, a.State, fmt.Sprint(a.Zip)} {
				if p != "" && p != "<nil>" {
					parts = append(parts, p)
				}
			}
			rows = append(rows, site{v.LocationID, v.Name, strings.Join(parts, ", "), a.Country, v.Status, point{*v.GPS.Latitude, *v.GPS.Longitude}, v.PowerKilowatt, v.StallCount})
		}
		if tok, _ := d.Token(); tok != json.Delim(']') || len(rows) == 0 {
			return nil, bad("Incomplete catalog")
		}
		if e = s.put("native", "sites", rows); e != nil {
			return nil, e
		}
	}
	s.sites = rows
	s.expires = time.Now().Add(time.Hour)
	return rows, nil
}

var street = regexp.MustCompile(`^\s*\d+[A-Za-z]?\s+\S`)

var gpsPair = regexp.MustCompile(`^([+-]?[0-9]{1,3}(?:[.][0-9]+)?),[ ]*([+-]?[0-9]{1,3}(?:[.][0-9]+)?)$`)

func (s *server) geocode(ctx context.Context, q string) (place, error) {
	var p place
	k := strings.ToLower(strings.TrimSpace(q))
	if len(k) < 2 || len(k) > 200 {
		return p, bad("Check origin and destination")
	}
	if match := gpsPair.FindStringSubmatch(k); match != nil {
		lat, _ := strconv.ParseFloat(match[1], 64)
		lon, _ := strconv.ParseFloat(match[2], 64)
		if math.Abs(lat) > 90 || math.Abs(lon) > 180 {
			return p, bad("Check latitude and longitude")
		}
		return place{Query: q, Label: k, Point: point{lat, lon}}, nil
	}
	order := []string{"geocode", "geocode_census"}
	if street.MatchString(q) {
		order[0], order[1] = order[1], order[0]
	}
	for _, ns := range order {
		if s.get(ns, k, 30*day, &p) {
			return p, nil
		}
		if ns == "geocode" {
			var out struct {
				Features []struct {
					Geometry   struct{ Coordinates [2]float64 }
					Properties struct{ Name, City, State, Country string }
				}
			}
			if request(ctx, env("PHOTON_BASE_URL", "https://photon.komoot.io")+"/api/?q="+url.QueryEscape(q)+"&limit=1", &out) != nil || len(out.Features) == 0 {
				continue
			}
			f := out.Features[0]
			a := f.Properties
			parts := []string{}
			seen := map[string]bool{"": true}
			for _, v := range []string{a.Name, a.City, a.State, a.Country} {
				if !seen[v] {
					parts = append(parts, v)
					seen[v] = true
				}
			}
			p = place{q, strings.Join(parts, ", "), point{f.Geometry.Coordinates[1], f.Geometry.Coordinates[0]}}
		} else {
			var out struct {
				Result struct {
					AddressMatches []struct {
						MatchedAddress string
						Coordinates    struct{ X, Y float64 }
					}
				}
			}
			if request(ctx, env("CENSUS_GEOCODER_URL", "https://geocoding.geo.census.gov")+"/geocoder/locations/onelineaddress?address="+url.QueryEscape(q)+"&benchmark=Public_AR_Current&format=json", &out) != nil || len(out.Result.AddressMatches) == 0 {
				continue
			}
			m := out.Result.AddressMatches[0]
			p = place{q, m.MatchedAddress, point{m.Coordinates.Y, m.Coordinates.X}}
		}
		return p, s.put(ns, k, p)
	}
	return p, bad("Could not locate " + q)
}
func (s *server) zone(ctx context.Context, p point) string {
	k := fmt.Sprintf("%.4f,%.4f", p.Lat, p.Lon)
	var entry struct {
		Zone string `json:"timezone"`
	}
	if s.get("timezone", k, 180*day, &entry) {
		return entry.Zone
	}
	var m obj
	if request(ctx, env("TIMEZONE_API_URL", "https://timeapi.io/api/timezone/coordinate")+fmt.Sprintf("?latitude=%v&longitude=%v", p.Lat, p.Lon), &m) != nil {
		return ""
	}
	for _, k2 := range []string{"timeZone", "timezone", "time_zone", "timeZoneId", "zoneName"} {
		if z, ok := m[k2].(string); ok && z != "" {
			if _, e := time.LoadLocation(z); e == nil {
				entry.Zone = z
				s.put("timezone", k, entry)
				return z
			}
		}
	}
	return ""
}
func (p point) coords() string { return fmt.Sprintf("%.6f,%.6f", p.Lon, p.Lat) }

// Match existing Python cache keys, including separators and integral floats.
func number(n float64) string {
	v := strconv.FormatFloat(n, 'f', -1, 64)
	if !strings.Contains(v, ".") {
		v += ".0"
	}
	return v
}
func (p point) key() string {
	return fmt.Sprintf(`{"lat": %s, "lon": %s}`, number(p.Lat), number(p.Lon))
}
func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func osrm() string         { return env("OSRM_BASE_URL", "https://router.project-osrm.org") }
func (s *server) route(ctx context.Context, a, b point, alt bool) (road, error) {
	key := hash(fmt.Sprintf(`{"a": %t, "d": %s, "o": %s}`, alt, b.key(), a.key()))
	var routes []road
	if !s.get("route", key, 7*day, &routes) || len(routes) == 0 {
		var out struct {
			Routes []struct {
				Distance, Duration float64
				Geometry           struct{ Coordinates [][2]float64 }
			}
		}
		err := request(ctx, osrm()+"/route/v1/driving/"+a.coords()+";"+b.coords()+"?overview=full&geometries=geojson&steps=false&alternatives="+strconv.FormatBool(alt), &out)
		if err != nil {
			return road{}, err
		}
		if len(out.Routes) == 0 {
			return road{}, bad("No driving route found")
		}
		for _, r := range out.Routes {
			routes = append(routes, road{r.Distance * .000621371, r.Duration / 60, r.Geometry.Coordinates})
		}
		s.put("route", key, routes)
	}
	best := routes[0]
	for _, v := range routes {
		if v.Minutes < best.Minutes {
			best = v
		}
	}
	return best, nil
}
func (s *server) table(ctx context.Context, points []point) (matrix, error) {
	keys, coords := []string{}, []string{}
	for _, p := range points {
		keys = append(keys, p.key())
		coords = append(coords, p.coords())
	}
	key := hash("[" + strings.Join(keys, ", ") + "]")
	var m matrix
	if s.get("table", key, 7*day, &m) {
		return m, nil
	}
	var res struct{ Distances, Durations [][]*float64 }
	if e := request(ctx, osrm()+"/table/v1/driving/"+strings.Join(coords, ";")+"?annotations=distance,duration", &res); e != nil {
		return m, e
	}
	for _, rows := range [][][]*float64{res.Distances, res.Durations} {
		if len(rows) != len(points) {
			return m, bad("Incomplete road matrix")
		}
		for _, row := range rows {
			if len(row) != len(points) {
				return m, bad("Invalid road matrix")
			}
		}
	}
	for i, row := range res.Distances {
		for j, d := range row {
			if d != nil {
				*d *= .000621371
			}
			if t := res.Durations[i][j]; t != nil {
				*t /= 60
			}
		}
	}
	m = matrix{res.Distances, res.Durations}
	return m, s.put("table", key, m)
}
func corridor(sites []site, r road, leg, limit int, width float64) []candidate {
	if len(r.Line) < 2 {
		return nil
	}
	const rad = math.Pi / 180
	const earth = 3958.7613
	line := [][2]float64{r.Line[0]}
	distance := 0.
	for i := 1; i < len(r.Line)-1; i++ {
		a, b := r.Line[i-1], r.Line[i]
		h := math.Pow(math.Sin((b[1]-a[1])*rad/2), 2) + math.Cos(a[1]*rad)*math.Cos(b[1]*rad)*math.Pow(math.Sin((b[0]-a[0])*rad/2), 2)
		distance += 2 * earth * math.Asin(math.Sqrt(h))
		if distance >= 4 {
			line = append(line, b)
			distance = 0
		}
	}
	line = append(line, r.Line[len(r.Line)-1])
	ref, x0, x1, y0, y1 := 0., 180., -180., 90., -90.
	for _, p := range line {
		ref += p[1]
		x0 = min(x0, p[0])
		x1 = max(x1, p[0])
		y0 = min(y0, p[1])
		y1 = max(y1, p[1])
	}
	scale := math.Cos(ref / float64(len(line)) * rad)
	dx, dy := width/(69*max(.2, scale)), width/69
	lengths := make([]float64, len(line))
	for i, p := range line {
		line[i] = [2]float64{p[0] * rad * scale * earth, p[1] * rad * earth}
		if i > 0 {
			lengths[i] = lengths[i-1] + math.Hypot(line[i][0]-line[i-1][0], line[i][1]-line[i-1][1])
		}
	}
	total := lengths[len(line)-1]
	if total == 0 {
		total = 1
	}
	list := []candidate{}
	for _, c := range sites {
		if c.P.Lon < x0-dx || c.P.Lon > x1+dx || c.P.Lat < y0-dy || c.P.Lat > y1+dy {
			continue
		}
		x, y := c.P.Lon*rad*scale*earth, c.P.Lat*rad*earth
		best, pos := math.Inf(1), 0.
		for i, a := range line[:len(line)-1] {
			u, v := line[i+1][0]-a[0], line[i+1][1]-a[1]
			den := u*u + v*v
			t := 0.
			if den > 0 {
				t = max(0, min(1, ((x-a[0])*u+(y-a[1])*v)/den))
			}
			d := math.Hypot(x-(a[0]+t*u), y-(a[1]+t*v))
			if d < best {
				best = d
				pos = (lengths[i] + t*(lengths[i+1]-lengths[i])) / total
			}
		}
		if best <= width {
			list = append(list, candidate{c, best, pos, leg})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Progress < list[j].Progress })
	sort.SliceStable(list, func(i, j int) bool { return list[i].Distance < list[j].Distance })
	seen := map[string]bool{}
	picked := []candidate{}
	for i := 0; i < limit; i++ {
		for _, v := range list {
			if !seen[v.ID] && v.Progress >= float64(i)/float64(limit) && v.Progress <= float64(i+1)/float64(limit) {
				picked = append(picked, v)
				seen[v.ID] = true
				break
			}
		}
	}
	for _, v := range list {
		if len(picked) >= limit {
			break
		}
		if !seen[v.ID] {
			picked = append(picked, v)
			seen[v.ID] = true
		}
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].Progress < picked[j].Progress })
	for i := range picked {
		picked[i].Progress += float64(leg)
	}
	return picked
}
