/* Trip mode: start once, then just open the site. Everything is remembered on this device.
   A website cannot read the car, so battery, range and Wh/mi are estimates between the
   times the driver types the real battery level. Estimates lean low on purpose. */
const TRIP_KEY = 'teslafare.trip.v1';
const DRAIN_CUSHION = 1.1;
let trip = readTrip(), tripBusy = false, tripTimer, pendingSoc = null, tripNote = '', tripFull = false, hereMarker = null;

function readTrip() {
  try {
    const t = JSON.parse(localStorage.getItem(TRIP_KEY));
    return t?.v === 1 && t.request && Array.isArray(t.geo) ? t : null;
  } catch (_) { return null; }
}
function saveTrip() {
  try { localStorage.setItem(TRIP_KEY, JSON.stringify(trip)); }
  catch (_) { tripNote = 'This browser is not saving data, so the trip will be lost if you close the page.'; }
}
function milesBetween(a, b) {
  const rad = Math.PI / 180;
  const h = Math.sin((b[1] - a[1]) * rad / 2) ** 2 + Math.cos(a[1] * rad) * Math.cos(b[1] * rad) * Math.sin((b[0] - a[0]) * rad / 2) ** 2;
  return 7917.5 * Math.asin(Math.sqrt(h));
}
const lineMiles = geo => geo.slice(1).reduce((sum, p, i) => sum + milesBetween(geo[i], p), 0);
// Nearest point on the route: how far along it, and how far off it.
function alongRoute(geo, here) {
  let best = {off:Infinity, at:0}, walked = 0;
  const kx = Math.cos(here[1] * Math.PI / 180);
  for (let i = 1; i < geo.length; i++) {
    const a = geo[i - 1], b = geo[i], length = milesBetween(a, b);
    const dx = (b[0] - a[0]) * kx, dy = b[1] - a[1], size = dx * dx + dy * dy;
    const t = size ? Math.max(0, Math.min(1, ((here[0] - a[0]) * kx * dx + (here[1] - a[1]) * dy) / size)) : 0;
    const off = milesBetween(here, [a[0] + (b[0] - a[0]) * t, a[1] + dy * t]);
    if (off < best.off) best = {off, at:walked + length * t};
    walked += length;
  }
  return best;
}
function tripSoc() { return Math.max(0, trip.soc - trip.miles * trip.wh / 10 / trip.kwh * DRAIN_CUSHION); }
function tripRange(soc) { return Math.max(0, Math.floor((soc - trip.reserve) * trip.kwh * 10 / trip.wh / DRAIN_CUSHION)); }
function moveTo(here) {
  const spot = alongRoute(trip.geo, here), at = spot.at * trip.scale;
  const straight = milesBetween(trip.here, here);
  // Off the route or turned around: count at least the straight line, plus the detour.
  const driven = straight < .15 ? 0 : spot.off > 15 ? straight * 1.25 : Math.max(at - trip.at, straight) + (spot.off > 1 ? spot.off : 0);
  trip.miles += driven;
  trip.total += driven;
  trip.sincePlan += driven;
  trip.at = at;
  trip.off = spot.off;
  trip.here = here;
  trip.seen = Date.now();
}
function confirmSoc(soc, charged) {
  const used = trip.soc - soc;
  if (!charged && trip.miles >= 20 && used >= 8) {
    const real = Math.round(used / 100 * trip.kwh * 1000 / trip.miles);
    // A very low result usually means a charge was not reported. Never trust it.
    if (real >= trip.wh * .8 && real >= 120 && real <= 600) { trip.wh = real; trip.learned = true; }
  }
  trip.soc = soc;
  trip.miles = 0;
  trip.confirmed = Date.now();
}
const clockText = at => new Date(at).toLocaleTimeString([], {hour:'numeric', minute:'2-digit'});

/* Called by runTrip */
function tripModePlanned(data, plan, payload) {
  if (!payload.leave_now) return;
  const o = data.origin?.coordinate, d = data.destination?.coordinate;
  if (!o || !d) return;
  const base = data.base_route.geometry || [];
  const path = plan?.route_geometry?.length ? plan.route_geometry : base;
  const step = Math.ceil(path.length / 1500) || 1;
  const geo = path.filter((_, i) => i % step === 0 || i === path.length - 1);
  if (geo.length < 2) return;
  const measured = lineMiles(base);
  const car = data.vehicle_assumptions;
  const keep = trip && trip.request.to_location === payload.to_location ? trip : null;
  trip = {
    v:1, started:keep?.started || Date.now(), total:keep?.total || 0, shareId:keep?.shareId || null,
    learned:keep?.learned || false, request:{...payload}, to:data.destination.label || payload.to_location, dest:[d.lon, d.lat],
    kwh:car.battery_usable_kwh, wh:car.highway_wh_per_mile, reserve:payload.min_charger_soc ?? 10,
    soc:keep ? keep.soc : payload.starting_soc, miles:keep ? keep.miles : 0, confirmed:keep?.confirmed || Date.now(),
    here:[o.lon, o.lat], seen:Date.now(), geo, scale:measured > 1 ? Math.max(1, data.base_route.distance_miles / measured) : 1,
    at:0, off:0, sincePlan:0, planned:Date.now(), ok:Boolean(plan),
    stops:(plan?.stops || []).map(s => ({name:s.station_name, miles:s.miles_from_start ?? 0, lat:s.coordinate.lat, lon:s.coordinate.lon,
      to:Math.ceil(s.departure_soc), min:s.charging_minutes, price:s.price_per_kwh, guess:Boolean(s.price_is_estimate), tag:priceLabel(chargerById(s.station_id))})),
    visits:(plan?.waypoints || []).map(w => [w.coordinate.lon, w.coordinate.lat]),
  };
  if (pendingSoc != null) {
    trip.soc = pendingSoc;
    trip.miles = 0;
    trip.confirmed = Date.now();
    pendingSoc = null;
  }
  tripNote = '';
  saveTrip();
  const starting = !document.body.classList.contains('trip-live');
  renderTrip();
  if (starting) scrollTo(0, 0);
}
function tripModeFailed(message) {
  pendingSoc = null;
  if (!trip || !document.body.classList.contains('trip-live')) return false;
  tripNote = `${message} Using the plan from ${clockText(trip.planned)}.`;
  renderTrip();
  return true;
}

function renderTrip() {
  const panel = field('trip-live');
  document.body.classList.toggle('trip-live', Boolean(trip));
  document.body.classList.toggle('trip-full', Boolean(trip) && tripFull);
  document.body.classList.toggle('trip-no-route', Boolean(trip) && !trip.ok);
  panel.hidden = !trip;
  if (!trip) return;
  const soc = tripSoc(), next = trip.stops.find(s => s.miles > trip.at - 1), passed = trip.stops.find(s => s.miles <= trip.at - 1);
  const left = next ? Math.max(0, next.miles - trip.at) : null;
  const arrive = next ? soc - left * trip.wh / 10 / trip.kwh * DRAIN_CUSHION : null;
  const arrived = milesBetween(trip.here, trip.dest) < 1;
  const risky = next && arrive < 5;
  panel.innerHTML = `
    <div class="tl-head"><h2>To ${esc(trip.to.split(',').slice(0, 2).join(','))}</h2><span>${Math.round(trip.total)} mi driven</span></div>
    ${tripNote ? `<p class="warning" role="status">${esc(tripNote)}</p>` : ''}
    ${arrived ? '<p class="tl-done">You made it. End the trip when you are ready.</p>' : ''}
    <div class="tl-big">
      <div><b>~${Math.floor(soc)}%</b><span>battery</span></div>
      <div><b>~${tripRange(soc)}</b><span>mi to ${trip.reserve}%</span></div>
      <div><b>${Math.round(trip.wh)}</b><span>Wh/mi${trip.learned ? ', measured' : ''}</span></div>
    </div>
    ${arrived ? '' : next ? `<div class="tl-next ${risky ? 'risky' : ''}">
      <h3>${risky ? 'Too close to call: check the car first' : 'Next charger'}</h3>
      <p class="tl-name">${esc(next.name)}</p>
      <p>${Math.round(left)} mi away · arrive ${arrive > 0 ? `~${Math.floor(arrive)}%` : 'out of range'} · charge to ${next.to}%<br>${next.guess ? 'Price not checked' : `$${next.price.toFixed(2)}/kWh · ${esc(next.tag || 'Saved')} · verify in car`}</p>
      <a class="primary-btn nc-go" target="_blank" rel="noopener" href="${esc(googleMapsUrl({lat:next.lat, lon:next.lon}))}">Directions to charger</a></div>`
      : trip.ok ? '<div class="tl-next"><h3>No more charging needed</h3><p>Your destination is within modeled range. Check the car before skipping a charger.</p></div>' : '<p class="warning">No full plan fits this battery level. Reachable chargers are listed below.</p>'}
    ${passed ? `<p class="warning">You passed ${esc(passed.name)}. If you charged, tick it and type your battery.</p>` : ''}
    <form class="tl-soc"><label>Car's battery %<input type="number" inputmode="numeric" min="1" max="100" step="1" required placeholder="${Math.floor(soc)}"></label><label class="tl-charged"><input type="checkbox"><span>I charged</span></label><button class="ghost-btn" type="submit">Update</button></form>
    <p class="tl-fine">Location ${clockText(trip.seen)}. Battery and range are low-side estimates since ${clockText(trip.confirmed)}. The car has the final say. Use while parked.</p>
    <div class="tl-actions"><button type="button" class="ghost-btn" data-do="check">${tripBusy ? 'Checking…' : 'Check again'}</button><button type="button" class="ghost-btn" data-do="full">${tripFull ? 'Hide full plan' : 'Full plan'}</button>${tripData && selectedPlan ? '<button type="button" class="ghost-btn" data-do="share">Share trip</button>' : ''}<button type="button" class="ghost-btn" data-do="end">End trip</button></div>`;
  panel.querySelector('form').onsubmit = event => {
    event.preventDefault();
    if (tripBusy) return;
    confirmSoc(Number(panel.querySelector('input').value), panel.querySelector('.tl-charged input').checked);
    saveTrip();
    checkTrip(true);
  };
  const share = panel.querySelector('[data-do=share]');
  if (share) share.onclick = () => field('share-trip').click();
  panel.querySelector('[data-do=check]').onclick = () => checkTrip(true);
  panel.querySelector('[data-do=full]').onclick = () => { tripFull = !tripFull; renderTrip(); };
  panel.querySelector('[data-do=end]').onclick = event => {
    if (event.currentTarget.dataset.sure) return endTrip();
    event.currentTarget.dataset.sure = '1';
    event.currentTarget.textContent = 'Tap again to end';
  };
  showHere();
}
function showHere() {
  if (!trip || typeof L === 'undefined') return;
  if (!map && !tripData) return;
  if (!map) return;
  hereMarker?.remove();
  hereMarker = L.circleMarker([trip.here[1], trip.here[0]], {radius:9, color:'#fff', weight:3, fillColor:'#3b82f6', fillOpacity:1}).addTo(map);
  if (!tripFull) { map.invalidateSize(); map.setView([trip.here[1], trip.here[0]], 9, {animate:false}); }
}
function endTrip() {
  trip = null;
  tripNote = '';
  try { localStorage.removeItem(TRIP_KEY); } catch (_) {}
  location.replace('/');
}

const locate = () => new Promise((resolve, reject) => navigator.geolocation
  ? navigator.geolocation.getCurrentPosition(({coords}) => resolve([coords.longitude, coords.latitude]), reject, {enableHighAccuracy:true, timeout:15000, maximumAge:15000})
  : reject(Error('unavailable')));

async function checkTrip(force) {
  if (!trip || tripBusy || locating) return;
  tripBusy = true;
  tripNote = '';
  const typing = document.activeElement?.closest?.('.tl-soc');
  if (!typing) renderTrip();
  try {
    let here;
    try { here = await locate(); }
    catch (_) { tripNote = 'Location is off or unavailable, so this shows your last known spot.'; return; }
    if (!trip) return;
    moveTo(here);
    saveTrip();
    const soc = Math.floor(tripSoc());
    if (milesBetween(here, trip.dest) < 1) return;
    if (soc < 1) { tripNote = 'The estimate has run out. Type the battery the car shows.'; return; }
    if (!force && trip.sincePlan < 10 && trip.off < 3 && tripData) return;
    field('from').value = `${here[1].toFixed(5)}, ${here[0].toFixed(5)}`;
    field('to').value = trip.request.to_location;
    field('starting-soc').value = soc;
    const kept = (trip.request.stops || []).filter((_, i) => !trip.visits[i] || alongRoute(trip.geo, trip.visits[i]).at * trip.scale > trip.at + .5);
    await runTrip({...trip.request, from_location:field('from').value, starting_soc:soc, observed_wh_per_mile:trip.wh, remaining_miles:0,
      stops:kept, price_overrides:myPricesPayload(), prior_price_sessions:field('use-charger-cache').checked ? recentSessions().map(e => e.id) : [],
      price_session:(priceSession = newPriceSession())});
  } finally {
    tripBusy = false;
    if (!document.activeElement?.closest?.('.tl-soc')) renderTrip();
  }
}

/* Sharing: the link you saved opens the same trip again on the phone that is driving it. */
function tripModeShared(id) { if (trip) { trip.shareId = id; saveTrip(); } }
function tripModeOffer(id) {
  const box = field('share-status');
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'primary-btn';
  button.textContent = 'Drive this trip on this phone';
  button.onclick = () => {
    const to = field('to').value;
    sharedTripId = id;
    toggleForm(true);
    setLive(false);
    setLive(true);
    field('to').value = to;
    field('gps').click();
  };
  box.append(document.createElement('br'), button);
}
let sharedTripId = null;

field('trip-form').addEventListener('submit', () => {
  if (!liveMode || locating) return;
  const link = sharedTripId;
  trip = null;
  pendingSoc = Number(field('starting-soc').value);
  if (link) { sharedTripId = null; const wait = setInterval(() => { if (trip) { tripModeShared(link); clearInterval(wait); } }, 500); setTimeout(() => clearInterval(wait), 120000); }
});
document.addEventListener('visibilitychange', () => { if (!document.hidden) checkTrip(false); });
tripTimer = setInterval(() => { if (!document.hidden) checkTrip(false); }, 60000);
if (trip) {
  const path = location.pathname.match(/^\/trip\/([0-9a-f-]{36})\/?$/i);
  if (path && path[1] !== trip.shareId) trip = null; // Someone else's link: leave the saved trip alone on disk.
  else if (Date.now() - trip.seen > 2 * 86400000) { tripNote = 'This trip is over two days old. End it if you are done.'; renderTrip(); }
  else { if (!liveMode) setLive(true); toggleForm(false); renderTrip(); checkTrip(true); }
}
