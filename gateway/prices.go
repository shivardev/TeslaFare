package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type band struct {
	Start int       `json:"start_minute"`
	End   int       `json:"end_minute"`
	Price float64   `json:"price_per_kwh"`
	Days  []int     `json:"days"`
	Rates []float64 `json:"minute_rates"`
}
type price struct {
	Kind       string  `json:"kind"`
	Currency   string  `json:"currency"`
	Unit       string  `json:"unit"`
	Bands      []band  `json:"bands"`
	Zone       string  `json:"timezone,omitempty"`
	URL        string  `json:"source_url,omitempty"`
	Note       string  `json:"note,omitempty"`
	At         string  `json:"fetched_at,omitempty"`
	Congestion float64 `json:"congestion_per_minute,omitempty"`
}
type record struct {
	Name    string `json:"name"`
	P       *price `json:"pricing"`
	Updated string `json:"pricing_updated_at"`
	Source  string `json:"pricing_source,omitempty"`
}

func (p *price) usable() bool {
	return p != nil && (p.Kind == "flat" || p.Kind == "time_of_use") && len(p.Bands) > 0
}
func (p *price) summary() string {
	lo, hi := math.Inf(1), 0.
	unit := "kWh"
	for _, b := range p.Bands {
		values := []float64{b.Price}
		if len(b.Rates) > 0 {
			values = b.Rates
			unit = "min"
		}
		for _, v := range values {
			lo = min(lo, v)
			hi = max(hi, v)
		}
	}
	if lo == hi {
		return fmt.Sprintf("$%.2f/%s", lo, unit)
	}
	return fmt.Sprintf("$%.2f–$%.2f/%s", lo, hi, unit)
}
func flat(rate float64, note string) *price {
	return &price{Kind: "flat", Currency: "USD", Unit: "kwh", Note: note, Bands: []band{{Price: rate, Days: []int{}, Rates: []float64{}}}}
}

type book struct {
	FeeType, Uom, VehicleMakeType, Days, StartTime, EndTime                                string
	IsTou                                                                                  bool
	RateBase, RateTier1, RateTier2, RateMinTier1, RateMinTier2, RateMinTier3, RateMinTier4 *float64
}

func (r book) tiers() []float64 {
	if r.RateMinTier1 != nil && r.RateMinTier2 != nil && r.RateMinTier3 != nil && r.RateMinTier4 != nil {
		return []float64{*r.RateMinTier1, *r.RateMinTier2, *r.RateMinTier3, *r.RateMinTier4}
	}
	if r.RateTier1 != nil && r.RateTier2 != nil {
		return []float64{*r.RateTier1, *r.RateTier2, *r.RateTier2, *r.RateTier2}
	}
	if r.RateBase != nil {
		v := *r.RateBase
		return []float64{v, v, v, v}
	}
	return nil
}

var hhmm = regexp.MustCompile(`^([0-9]{1,2}):([0-5][0-9])(:[0-5][0-9])?$`)

func minute(s string) int {
	m := hhmm.FindStringSubmatch(s)
	if m == nil {
		return -1
	}
	h, _ := strconv.Atoi(m[1])
	n, _ := strconv.Atoi(m[2])
	return h*60 + n
}
func parsePrice(payload json.RawMessage, link string) (*price, error) {
	if len(payload) > 65536 {
		return nil, bad("Price payload too large")
	}
	var data struct {
		EffectivePricebooks []book
		TimeZone            string
		Data                json.RawMessage
	}
	for i := 0; i < 10; i++ {
		data.Data = nil
		data.EffectivePricebooks = nil
		if json.Unmarshal(payload, &data) != nil {
			return nil, bad("Invalid pricebook")
		}
		if len(data.Data) == 0 {
			break
		}
		payload = data.Data
	}
	if len(data.EffectivePricebooks) > 60 {
		return nil, bad("Too many price rows")
	}
	for _, unit := range []string{"kwh", "min"} {
		p := &price{Kind: "flat", Currency: "USD", Unit: "kwh", Zone: data.TimeZone, URL: link, At: stamp(time.Now())}
		var fixed []band
		for _, r := range data.EffectivePricebooks {
			if r.VehicleMakeType != "TSLA" {
				continue
			}
			if unit == "min" && r.FeeType == "CONGESTION" && r.RateBase != nil {
				p.Congestion = *r.RateBase
			}
			if r.FeeType != "CHARGING" || !strings.EqualFold(r.Uom, unit) {
				continue
			}
			b := band{Days: []int{}, Rates: []float64{}}
			if unit == "min" {
				p.Unit = "minute"
				b.Rates = r.tiers()
				if len(b.Rates) == 0 {
					continue
				}
				for _, v := range b.Rates {
					if v < .02 || v > 5 {
						return nil, bad("Invalid per-minute rate")
					}
				}
				for _, seg := range config.Curve {
					kw := seg[2]
					idx := 0
					for _, limit := range []float64{60, 100, 180} {
						if kw > limit {
							idx++
						}
					}
					b.Price += max(0, min(80, seg[1])-max(10, seg[0])) / 70 * 60 / kw * b.Rates[idx]
				}
				b.Price = math.RoundToEven(b.Price*1e4) / 1e4
			} else {
				if r.RateBase == nil {
					continue
				}
				b.Price = *r.RateBase
				if b.Price < .05 || b.Price > 1.5 {
					return nil, bad("Invalid kWh price")
				}
			}
			if r.IsTou {
				b.Start = minute(r.StartTime)
				b.End = minute(r.EndTime)
				if b.Start < 0 || b.Start >= 1440 || b.End < 0 || b.End > 1440 {
					return nil, bad("Invalid time range")
				}
				if r.Days != "" {
					for _, d := range strings.Split(r.Days, ",") {
						v, e := strconv.Atoi(strings.TrimSpace(d))
						if e != nil || v < 0 || v > 6 {
							return nil, bad("Invalid weekday")
						}
						b.Days = append(b.Days, v)
					}
				}
				p.Bands = append(p.Bands, b)
				p.Kind = "time_of_use"
			} else {
				fixed = append(fixed, b)
			}
		}
		if len(p.Bands) > 48 {
			return nil, bad("Too many price bands")
		}
		if len(p.Bands) == 0 && len(fixed) > 0 {
			p.Bands = fixed[:1]
		}
		if p.usable() {
			return p, nil
		}
	}
	return nil, bad("No Tesla charging price found")
}
func (s *server) rates() (map[string]record, error) {
	out := map[string]record{}
	rows, err := s.db.Query("SELECT id,record FROM rates")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		var v record
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}
func saveRate(tx *sql.Tx, id string, v record) error {
	if v.P == nil {
		_, err := tx.Exec("DELETE FROM rates WHERE id=?", id)
		return err
	}
	_, err := tx.Exec("INSERT OR REPLACE INTO rates(id,record) VALUES(?,?)", id, enc(v))
	return err
}

// Import once, one station at a time. Never overwrite a later native edit on restart.
func (s *server) importFile(path string) error {
	var marker string
	if s.db.QueryRow("SELECT value FROM metadata WHERE key='import'").Scan(&marker) == nil {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return s.importRates(f, true)
}
func (s *server) importRates(reader io.Reader, initial bool) error {
	d := json.NewDecoder(reader)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return bad("Invalid price file")
	}
	found := false
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return err
		}
		if k != "prices" && k != "chargers" {
			var skip json.RawMessage
			if err = d.Decode(&skip); err != nil {
				return err
			}
			continue
		}
		if tok, _ := d.Token(); tok != json.Delim('{') {
			return bad("Missing records")
		}
		found = true
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			id := key.(string)
			var v record
			if err = d.Decode(&v); err != nil {
				return err
			}
			if v.P == nil {
				continue
			}
			if !initial {
				if !v.P.usable() {
					continue
				}
				var previous string
				if tx.QueryRow("SELECT record FROM rates WHERE id=?", id).Scan(&previous) == nil {
					var old record
					json.Unmarshal([]byte(previous), &old)
					if old.Updated >= v.Updated || old.Source == "manual" {
						continue
					}
				}
				v.Source = "central"
			}
			if err = saveRate(tx, id, v); err != nil {
				return err
			}
		}
		if _, err = d.Token(); err != nil {
			return err
		}
	}
	if _, err = d.Token(); err != nil || !found {
		return bad("Incomplete price file")
	}
	if initial {
		if _, err = tx.Exec("INSERT INTO metadata VALUES('import','done')"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *server) prices(r *http.Request) (any, error) {
	records, err := s.rates()
	if err != nil {
		return nil, err
	}
	out := obj{}
	if strings.HasSuffix(r.URL.Path, "/status") {
		for i, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
			if i >= 100 {
				break
			}
			if v := records[id]; v.P.usable() {
				out[id] = v.Updated
			}
		}
		return obj{"prices": out}, nil
	}
	for id, v := range records {
		if v.P.usable() && v.Source != "manual" && !strings.HasPrefix(v.P.Note, "User-entered") && !strings.HasPrefix(v.P.Note, "Historical observed") {
			v.Source = ""
			out[id] = v
		}
	}
	return obj{"version": 1, "prices": out}, nil
}
