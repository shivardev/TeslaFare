package main

import (
	_ "embed"
	"encoding/json"
	"os"
	"strconv"
)

type car struct {
	ID, Label  string
	Battery    float64      `json:"battery_usable_kwh"`
	Efficiency float64      `json:"highway_wh_per_mile"`
	Curve      [][3]float64 `json:"charging_curve_kw"`
}

//go:embed config.json
var data []byte
var config struct {
	Cars    map[string]car
	Curve   [][3]float64
	Replays map[string]obj
}

func init() {
	if e := json.Unmarshal(data, &config); e != nil {
		panic(e)
	}
}
func setting(k string, d float64) float64 {
	v, e := strconv.ParseFloat(os.Getenv(k), 64)
	if e != nil {
		return d
	}
	return v
}
