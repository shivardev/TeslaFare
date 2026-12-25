"""Build the original pages without importing FastAPI or accessing runtime data."""
import argparse
from pathlib import Path
import shutil
import sys
import re
from jinja2 import Environment, FileSystemLoader

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from app.config import vehicle

def build(out, api):
    if not re.fullmatch(r"(?:https://[a-zA-Z0-9.-]+|http://(?:localhost|127\.0\.0\.1))(?::[0-9]+)?", api):
        raise ValueError("Use a bare HTTPS API origin or local loopback URL")
    env = Environment(loader=FileSystemLoader(ROOT/'app/templates'), autoescape=True)
    context = dict(api_origin=api, vehicle_groups=vehicle.profile_groups(),
                   default_vehicle_id=vehicle.DEFAULT_VEHICLE_PROFILE_ID,
                   custom_default_peak_kw=vehicle.CUSTOM_DEFAULT_PEAK_KW, rows=[])
    for template, target in [('index','index.html'),('collect','collect/index.html'),('prices','debug/prices/index.html')]:
        path = out / target
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(env.get_template(template+'.html').render(**context))
    (out/'static').mkdir(exist_ok=True)
    for name in ['api.js','app.js','diagnostics.js','style.css','optimizer.js','browser-trip.js','trip-mode.js','manifest.webmanifest','icon-180.png','icon-512.png']:
        shutil.copyfile(ROOT/'app/static'/name, out/'static'/name)
    (out/'_redirects').write_text('/trip/:id /index.html 200\n')
    (out/'_headers').write_text('/*\n  Cache-Control: no-cache\n  Referrer-Policy: strict-origin-when-cross-origin\n')

if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--api', required=True)
    parser.add_argument('--out', type=Path, default=ROOT/'frontend/dist')
    args = parser.parse_args()
    build(args.out,args.api.rstrip('/'))
