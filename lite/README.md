# TeslaFare Lite

This standalone React and Go planner runs alongside the original app. One Go binary embeds the page, worker, vehicle profiles and saved station prices. The server streams geocoding and road requests to Photon and OSRM and caches a compact list of open supercharge.info sites for 12 hours. No Python, Node, database or Docker is needed at runtime.

## Build on Fedora

Use Node 22 and Go 1.23 or later. Run these commands from the lite directory. The frontend build reads the original project's app/data/price_seed.json.

```sh
npm ci
npm test
npm run build
go test ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o teslafare .
./teslafare
```

Open http://127.0.0.1:8801 on the same machine. The default listener is local only. The service has no sign-in. Keep it private. The health check is GET /health.

## Raspberry Pi Zero 2 W with 32-bit Raspberry Pi OS

After building the frontend, cross-compile on Fedora.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o teslafare-arm .
```

Only the resulting binary and optional price file need to go on the Pi. Run with `GOMEMLIMIT=32MiB ./teslafare-arm` for a soft Go memory target. Use SSH port forwarding to access a loopback listener from another computer.

## Prices and trip data

To use a snapshot from the original local server, export it and start Lite with the file. Restart Lite after replacing the file.

```sh
curl --fail --silent --show-error http://127.0.0.1:8800/api/prices/export -o prices.json
./teslafare -prices prices.json
```

The browser stores the last submitted form, exclusions and price overrides in local storage. Clear them with **Clear saved trip and prices**. The worker keeps the most recent road matrix in memory while the tab stays open. Address searches, route coordinates and map tiles go to external providers. The Go app does not persist trip requests.

## Planning assumptions

- Check the resolved start and end locations. The planner uses the first geocoder match or accepts latitude, longitude.
- The worker searches every 30 minutes from the selected device-local departure. It uses station-local time at arrival for rates, applies power limits and compares the lowest modeled cost per departure.
- This is a bounded search. Up to 36 station candidates are distributed across route legs. Each intermediate stop is mandatory. The search prunes battery, time and cost alternatives and can miss a feasible or cheaper plan. Travel time excludes traffic, queues and plug-in overhead.
- Saved prices may be stale. The fallback and manual inputs assume USD. Confirm the route, current prices, battery and availability in Tesla navigation.
- The original app still handles automatic price collection, shared links, replay and detailed charger explanations. Its results can differ from Lite. Vehicle assumptions in src/cars.json are a snapshot of app/config/vehicle.py.
