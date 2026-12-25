const assert = require('node:assert/strict');
const {optimize, search} = require('../app/static/optimizer.js');
const departure = '2026-12-25T12:01:00Z';
const points = [0, 90, 110, 130, 155];
const nodes = points.map((m, i) => ({
  kind: i === 0 ? 'origin' : i === 4 ? 'destination' : 'charger',
  leg: 0, progress: m/155, id: String(i), charger: {},
  pricing: {kind:'flat', bands:[{start_minute:0,end_minute:0,price_per_kwh:[0,.30,.27,.25,0][i]}]},
}));
const matrix = points.map(a => points.map(b => Math.abs(a-b)));
const inputs = {
  departures: [departure],
  graph: {nodes, distances_miles:matrix, durations_minutes:matrix, base_distance_miles:155, base_duration_minutes:155},
  cfg: {starting_soc:100, min_charger_soc:10, destination_soc:10, max_preferred_charge_soc:85, absolute_max_charge_soc:100, max_route_detour_percent:15,max_total_extra_driving_minutes:60,max_states:5000,results_per_departure:3},
  energy:{battery_usable_kwh:30,highway_wh_per_mile:300},
  charging:{battery_usable_kwh:30,curve_kw:[[0,100,100]]},
};
const {plans} = optimize(inputs,()=>{});
assert.equal(plans[0].stops.length,1);
assert.equal(plans[0].stops[0].miles_from_start,90);
assert.equal(plans[0].setup_minutes,5);
assert.equal(plans[0].total_minutes,155+5+plans[0].charging_minutes);
assert.ok(plans.some(p=>p.category==='CHEAPEST' && p.charging_cost < plans[0].charging_cost));
for(const plan of plans) {
  assert.ok(plan.arrival_soc >= 10 && plan.stops.every(s=>s.arrival_soc >= 10));
  assert.equal(Date.parse(plan.arrival_time)-Date.parse(departure),plan.total_minutes*60000);
}
assert.ok(search(inputs,departure,'2').every(p=>p.stops.some(s=>s.station_id==='2')));
inputs.cfg.starting_soc=99;
assert.equal(search(inputs,departure).length,0);
console.log('Road trip checks passed');
const {selectPlans} = require('../app/static/optimizer.js');
const sample=(h,c,n)=>({charging_cost:c,total_minutes:800+n*5,total_miles:680,
  departure_time:'2026-12-25T'+h+':00:00-06:00',
  stops:Array.from({length:n},(_,i)=>({miles_from_start:100*(i+1),charging_minutes:15,departure_soc:75}))});
const times = ['18','19','20'].map(h=>sample(h,31,3));
assert.equal(selectPlans(times,680,{preferred:'2026-12-25T19:00'})[0].departure_time,times[1].departure_time);
const pair = [sample('19',30.27,5),sample('19',34.41,3)];
assert.equal(selectPlans(pair,680,{min_stop_saving:3})[0].stops.length,3);
assert.equal(selectPlans(pair,680,{min_stop_saving:0})[0].stops.length,5);
inputs.cfg.starting_soc=100;
inputs.cfg.setup_minutes=0;
const direct=search(inputs,departure);
inputs.cfg.setup_minutes=5;
for (const p of search(inputs,departure)) {
 const baseline=direct.find(q=>JSON.stringify(q.indices)===JSON.stringify(p.indices)&&q.charging_cost===p.charging_cost);
 if(baseline) assert.ok(Math.abs(p.total_minutes-baseline.total_minutes-5*p.stops.length)<.01);
}
console.log('Departure ties, stop savings and overhead passed');
// Recreate a long leg where 12% higher consumption would exceed the battery.
const safer = structuredClone(inputs);
safer.cfg.starting_soc = 100;
safer.energy.highway_wh_per_mile = 250;
const guarded = optimize(safer,()=>{}).plans.find(p=>p.category==='MORE MARGIN');
assert.ok(guarded);
let soc = guarded.starting_soc;
for (const visit of [...guarded.stops, guarded]) {
  assert.ok(visit.arrival_soc - .12*(soc-visit.arrival_soc) >= 5);
  soc = visit.departure_soc;
}
console.log('Higher consumption reserve check passed');

// Same route at different departures. Each bar must match an independent
// run for that departure, even when the raw cheapest plan has extra stops.
const {lowMargin}=require('../app/static/optimizer.js');
const displayed = p => [p.departure_time,p.charging_cost,p.total_minutes,
  p.stops.map(s=>[s.station_id,s.departure_soc]),p.arrival_soc];
for (const prefer_margin of [undefined,true,false]) {
  const route=structuredClone(safer);
  if (prefer_margin !== undefined) route.cfg.prefer_margin=prefer_margin;
  const preferReserve = prefer_margin !== false;
  route.departures=['12','13','14'].map(h=>'2026-12-25T'+h+':01:00Z');
  const result=optimize(route,()=>{});
  assert.equal(result.departure_options.length,3);
  for (const bar of result.departure_options) {
    const one=optimize({...route,departures:[bar.departure_time]},()=>{});
    assert.deepEqual(displayed(bar),displayed(one.plans[0]));
    if(preferReserve) assert.equal(lowMargin(bar),false);
  }
  assert.deepEqual(displayed(result.plans[0]),displayed(result.departure_options.find(p=>p.departure_time===result.plans[0].departure_time)));
  assert.equal(result.plans[0].category==='MORE MARGIN',preferReserve);
  if (preferReserve) {
    assert.ok(result.plans.some(p => lowMargin(p) && p.charging_cost < result.plans[0].charging_cost));
    assert.equal(route.cfg.min_charger_soc,10);
    assert.equal(route.cfg.destination_soc,10);
  }
  assert.ok(result.plans.some(lowMargin));
}
for(const bar of optimize(inputs,()=>{}).departure_options) assert.equal(bar.stops.length,1);
console.log('Bar consistency, margin preference and lower-cost alternatives passed');

// First leg takes 90 min, so a 12:29 UTC departure arrives at 07:59
// in Chicago in December. The rate changes at 08:00 local time.
const boundary = structuredClone(inputs);
boundary.graph.nodes[1].timezone='America/Chicago';
boundary.graph.nodes[1].pricing={kind:'time_of_use',bands:[
 {start_minute:0,end_minute:480,price_per_kwh:.19},
 {start_minute:480,end_minute:1440,price_per_kwh:.41}
]};
for (const [minute,price,flag] of [[24,.19,false],[29,.19,true],[30,.41,false],[31,.41,false]]) {
  const result=search(boundary,'2026-12-25T12:'+minute+':00Z');
  assert.ok(result.length);
  for (const plan of result) {
    const stop=plan.stops[0];
    assert.equal(stop.price_per_kwh,price);
    assert.equal(stop.rate_boundary,flag);
    assert.ok(Math.abs(stop.cost-stop.kwh_purchased*price)<.011);
  }
}
console.log('Station-local rate before, at and after the price change passed');

const {smootherChoice,smoothStops}=require('../app/static/optimizer.js');
const rough={...sample('18',40.27,4),starting_soc:100,arrival_soc:16,waypoints:[]};
rough.stops.forEach((s,i)=>Object.assign(s,{arrival_soc:16,arrival_time:'2026-12-25T'+(19+i)+':00:00Z'}));
rough.stops[0].charging_minutes=2.8;
rough.stops[1].departure_soc=100;
const better=structuredClone(rough);
better.stops[0].charging_minutes=5;
better.stops[1].departure_soc=95;
better.charging_cost=43.27;
assert.equal(smoothStops(rough),false);
assert.equal(smootherChoice(rough,[better],680,{}).charging_cost,43.27);
for (const reject of [
 p=>p.charging_cost=43.28, p=>p.stops[0].charging_minutes=4.9,
 p=>p.stops[1].departure_soc=95.5,p=>p.stops[0].arrival_soc=10,
 p=>p.departure_time=departure
]) {
 const other=structuredClone(better);
 reject(other);
 assert.equal(smootherChoice(rough,[other],680,{}),undefined);
}
console.log('Same-time $3 limit, margin, 5-minute minimum and 95% maximum passed');
