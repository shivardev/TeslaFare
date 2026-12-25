from dataclasses import replace

import httpx
import pytest

from app import main
from app.db.cache import CacheDB
from app.models import Charger, Coordinate
from frontend.build import build


def test_pages_build_includes_original_routes_and_no_runtime_data(tmp_path):
    build(tmp_path, "https://api.example.org")
    for path in ("index.html", "collect/index.html", "debug/prices/index.html"):
        html = (tmp_path / path).read_text()
        assert 'content="https://api.example.org"' in html
        assert "/static/api.js" in html
        assert "{%" not in html
    assert "model_y_standard_2026" in (tmp_path / "index.html").read_text()
    assert "/trip/:id /index.html 200" in (tmp_path / "_redirects").read_text()
    assert not list(tmp_path.rglob("*.sqlite3"))
    assert not list(tmp_path.rglob("*.user.js"))
    with pytest.raises(ValueError):
        build(tmp_path, "https://user:password@api.example.org")


@pytest.mark.asyncio
async def test_helper_and_session_capture_across_origins(tmp_path, monkeypatch):
    monkeypatch.setattr(main, "settings", replace(main.settings, frontend_url="https://planner.example.org",
                        public_url="https://api.example.org", community_prices=False))
    monkeypatch.setattr(main, "cache", CacheDB(tmp_path / "prices.sqlite3"))
    monkeypatch.setattr(main, "price_sessions", {})
    station = Charger(id="1", location_id="example", name="Test", coordinate=Coordinate(lat=1, lon=1))

    async def catalog():
        return {"example": station}

    monkeypatch.setattr(main, "_catalog_by_id", catalog)
    session = main._price_session("test_session_01", create=True)
    session["stations"] = {"example"}
    url = "/api/price-sessions/test_session_01"
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=main.app), base_url="http://localhost") as client:
        script = (await client.get("/collector.user.js")).text
        assert "https://planner.example.org/*" in script
        assert "const SERVER = 'https://api.example.org'" in script
        assert "@connect      api.example.org" in script
        payload = {"data": {"effectivePricebooks": [
            {"feeType": "CHARGING", "uom": "kwh", "vehicleMakeType": "TSLA", "rateBase": 0.39, "isTou": False}
        ]}}
        response = await client.post(url + "/captured", json={"station_id": "example", "payload": payload})
        assert response.status_code == 200
        assert response.json()["shared"] == "skipped"
        main.price_sessions.clear()
        recovered = (await client.get(url)).json()["stations"]["example"]
        assert recovered["source"] == "captured"
        assert recovered["summary"] == "$0.39/kWh"
