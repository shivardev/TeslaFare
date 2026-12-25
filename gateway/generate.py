"""Bundle the same vehicle choices and replay data as the original app."""
import ast, json, sys
from dataclasses import asdict
from pathlib import Path
root = Path(__file__).resolve().parents[1]
sys.path.insert(0,str(root))
from app.config import vehicle as v
tree = ast.parse((root/'app/main.py').read_text())
replays = next(ast.literal_eval(n.value) for n in tree.body if isinstance(n,ast.Assign)
               and getattr(n.targets[0],'id',None)=='REPLAY_TRIPS')
cars = {k:dict(asdict(p),label=p.display_name) for k,p in v.VEHICLE_PROFILES.items()}
for alias,key in v.PROFILE_ALIASES.items():
    cars[alias]=cars[key]
(root/'gateway/config.json').write_text(json.dumps(dict(cars=cars,replays=replays,curve=v.CURVE_NCA_250)))
