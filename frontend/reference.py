"""Read a prepared graph on stdin and emit the Python planner's expected results."""
import json
import sys
from datetime import datetime

from pydantic import TypeAdapter
from app.optimizer.explain import explain_plan
from app.optimizer.graph import GraphContext
from app.optimizer.search import OptimizerConfig, choose_useful_plans, optimize_departure
from app.vehicle.charging import ChargingModel
from app.vehicle.energy import EnergyModel


def reference(inputs):
    graph = TypeAdapter(GraphContext).validate_python(inputs["graph"])
    cfg = OptimizerConfig(**inputs["cfg"])
    energy = EnergyModel(**inputs["energy"])
    charging = ChargingModel(**inputs["charging"])
    times = [datetime.fromisoformat(d) for d in inputs["departures"]]
    plans = []
    by_time = []
    for departure in times:
        options, _ = optimize_departure(graph, departure, energy, charging, cfg)
        by_time.append([p.model_copy() for p in options])
        plans.extend(options)
    chosen = choose_useful_plans(plans, graph.base_distance_miles)
    checks = {}
    if chosen:
        for node in graph.nodes:
            if node.kind == "charger" and len(checks) < 3:
                checks[node.id], _ = optimize_departure(
                    graph, times[0], energy, charging, cfg, required_station_id=node.id
                )
    return dict(by_time=by_time, chosen=chosen, checks=checks,
                explanations=[explain_plan(graph, p, energy, cfg) for p in chosen])


if __name__ == "__main__":
    data = json.load(sys.stdin)
    json.dump({"inputs": data, "expected": reference(data)}, sys.stdout,
              default=lambda value: value.model_dump(mode="json"))
