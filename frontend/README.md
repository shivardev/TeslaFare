# Static TeslaFare frontend

This build uses the original planner, pricing dashboard and diagnostic templates. The frontend and API can have separate origins. The browser worker runs the charging search, departure ranking, replay, explanations and what-if calculations. The Go service handles routing, price capture, validation, SQLite, shared links and trip preparation. A bounded JavaScript runtime in Go runs the same optimizer for clients that cannot run a worker. The standalone API runs without Python, Docker or Node.

## Battery reserve defaults

**Prefer more battery reserve** starts enabled for scheduled trips and Leave now. The planner prefers an option that keeps modeled arrivals at or above 5% with 12% higher consumption, when one is available. Cheaper alternatives remain selectable, with a warning if they fall below that margin. The browser remembers an explicit opt-out. The base charger and destination reserves both default to 10%.

## Public Pi deployment

The live frontend and API share https://teslaflare.blazingbane.com. Caddy serves /srv/teslafare and proxies API routes to 127.0.0.1:8805. The teslafare-public service uses its own .data/public.sqlite3, separate from the private preview. Collector management requires the owner key. Community writes are disabled. Browser captures can still update an individual trip. Keep /etc/teslafare/public.env private.

To rebuild the public static files from the repository root, run the following.

```sh
uv run python frontend/build.py --api https://teslaflare.blazingbane.com --out frontend/dist-public
(cd frontend/dist-public && zip -qr ../teslafare-public.zip .)
```

The checked-in Caddy block and systemd service are in gateway/teslafare.caddy and gateway/teslafare-public.service. If moving only the frontend to a new Pages origin, update FRONTEND_URL on the public service and retain the existing PUBLIC_URL. To keep the same public hostname on Pages instead, give the API its own reachable HTTPS origin and rebuild for that origin.

## Cloudflare Pages

Use the repository root as the build root. Set the build environment variable TESLAFARE_API to the public HTTPS origin of the API, without a path. Set the build command to the following and use **frontend/dist** as the output directory.

```sh
python3 -m pip install Jinja2==3.1.6 && python3 frontend/build.py --api "$TESLAFARE_API"
```

For a direct upload, use the contents of that same output directory, including _redirects and _headers. The local preview build points to loopback and is only for testing. Rebuild it with the public URL before uploading. Keep collector credentials, database files and .env off the static host.

The frontend origin is the final site URL, for example https://planner.example.org. The API origin is a separate address such as https://api.example.org. Set FRONTEND_URL to the exact frontend origin and PUBLIC_URL to the API origin in the Go service environment. The Pi unit reads these from ~/teslafare-preview/api.env. Restart the service after changing either value. Install the updated helper from the pricing page after changing origins. The helper needs both hostnames. The shared link opens at the frontend origin and loads its saved trip from the API.

## Private preview

Build from the repository root with Go 1.23 or later. The frontend build uses Python and Jinja2 at build time. Run the static preview and API in separate terminals.

```sh
uv run python frontend/build.py --api http://127.0.0.1:8803
python3 frontend/preview.py
```

```sh
(cd gateway && go test ./... && go build -o gateway-local .)
./gateway/gateway-local
```

The API listens on 127.0.0.1:8803. On first launch it imports app/data/price_seed.json. Set -seed to an existing superchargers.json when migrating. Use a backup of the previous SQLite file for -db to preserve cached roads, sessions and trip shares. Keep the original copy for rollback. SQLite is authoritative after import. Subsequent starts leave the existing prices intact. To refresh the vehicle profiles or replay scenarios after editing the Python reference, run python3 gateway/generate.py and rebuild the binary.

For 32-bit Raspberry Pi OS, cross-compile on Fedora from the gateway directory.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w" -o gateway-arm .
```

The Pi installation uses gateway/teslafare.service, the binary at ~/teslafare-preview/gateway/native, and app/static/collector.user.js and app/static/optimizer.js under the same project root. SQLite data lives in .data/native.sqlite3. The Pi system service starts at boot. The Fedora user services teslafare-pages and teslafare-preview-link start at login and forward only the private API through SSH. Visit http://127.0.0.1:8802 on Fedora. The original app on port 8800 has a separate database.

The Go deployment uses browser collection. It does not launch Selenium or Playwright for background price lookups. Skip-pricing requests report no pending browser lookups. CENTRAL_PRICE_URL is opt-in. CENTRAL_CONTRIBUTOR_KEY enables forwarding direct collector submissions. Set REQUIRE_COLLECTOR_KEY and COLLECTOR_KEY to restrict direct contributions, audit access and reversals. COMMUNITY_PRICES controls visitor contributions. COMMUNITY_PER_HOUR and COMMUNITY_CHANGE_THRESHOLD set additional limits.

Before public rollout, route only the gateway through the HTTPS reverse proxy, decide who can submit and revert prices, and configure the corresponding collector keys and limits. Origin checks govern browser access. They do not authenticate API callers. Keep the original deployment until real helper capture, rate limits and shared links have been tested on the final domains.

## Compare results against Python

The following checks the same prepared graph in both engines. It compares per-departure alternatives, ranked plans, explanations and up to three forced-station searches. Use public test locations because the preparation request contacts mapping providers.

```sh
curl -fsS http://127.0.0.1:8803/api/trip/prepare \
  -H 'Content-Type: application/json' \
  -d '{"from_location":"Nashville, TN","to_location":"Atlanta, GA","starting_soc":70,"desired_departure_time":"2026-12-25T09:00"}' \
  | uv run python -m frontend.reference | node frontend/compare.cjs
uv run --extra browser pytest -q
```

The search has a state budget and uses estimated vehicle consumption. Matching the server does not establish real-world accuracy. Verify battery margins and prices in the vehicle.
