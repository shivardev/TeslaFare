package main

import (
	"regexp"
	"strings"
)

var cityName = regexp.MustCompile(`^[\p{L} .'-]{2,65}$`)

// Use only the city field of a recognized geocoder result. Never fall back
// to the input query, which may contain a house number or GPS coordinates.
func shareCity(origin obj) string {
	if hidden, _ := origin["redacted"].(bool); hidden {
		city, _ := origin["label"].(string)
		if cityName.MatchString(city) {
			return city
		}
	}
	label, _ := origin["label"].(string)
	parts := strings.Split(label, ",")
	if len(parts) >= 4 {
		city := strings.TrimSpace(parts[len(parts)-3])
		if cityName.MatchString(city) {
			return city
		}
	}
	return "Private start"
}

func scrubShare(trip, plan, request obj) {
	if trip == nil {
		return
	}
	original, _ := trip["origin"].(obj)
	city := shareCity(original)
	trip["origin"] = obj{"label": city, "redacted": true}
	if request != nil {
		request["from_location"] = city
	}
	delete(trip, "trip_id")
	delete(trip, "escape_options")
	delete(trip, "replay_validation")
	if base, ok := trip["base_route"].(obj); ok {
		base["geometry"] = []any{}
	}
	// A polyline can reveal the driveway even if the text address is gone.
	strip := func(p obj) { delete(p, "route_geometry") }
	strip(plan)
	for _, key := range []string{"plans", "departure_options"} {
		rows, _ := trip[key].([]any)
		for _, row := range rows {
			p, _ := row.(obj)
			strip(p)
		}
	}
}
