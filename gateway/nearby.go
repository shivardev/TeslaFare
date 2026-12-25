package main

import (
	"math"
	"sort"
)

// Select without corridor or progress filtering. Distances displayed to
// drivers come from the road matrix, never from this geographic shortlist.
func nearestSites(origin point, catalog []site) []site {
	const rad = math.Pi / 180
	scale := math.Cos(origin.Lat * rad)
	distance := func(p point) float64 {
		return math.Hypot(p.Lat-origin.Lat, math.Remainder(p.Lon-origin.Lon, 360)*scale)
	}
	out := append([]site(nil), catalog...)
	sort.Slice(out, func(i, j int) bool { return distance(out[i].P) < distance(out[j].P) })
	return out[:min(len(out), 12)]
}

func escapeOptions(list []site, distances []*float64, start float64, car car) []obj {
	rows := []obj{}
	for i, c := range list {
		if distances[i] == nil {
			continue
		}
		miles := *distances[i]
		arrival := start - miles*car.Efficiency/(10*car.Battery)
		rows = append(rows, obj{"name": c.Name, "coordinate": c.P, "miles": miles, "arrival_soc": arrival})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i]["miles"].(float64) < rows[j]["miles"].(float64) })
	return rows
}
