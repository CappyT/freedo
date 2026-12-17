"""Tests of the import from the tado cloud: the mapping of the cloud answers, and
the steps of the options flow on a fake cloud. No test reaches the network."""

import json
from unittest.mock import patch

import pytest

import cloud


def block(day, start, celsius):
    setting = {"type": "HEATING", "power": "OFF", "temperature": None}
    if celsius is not None:
        setting = {"type": "HEATING", "power": "ON", "temperature": {"celsius": celsius}}
    return {"dayType": day, "start": start, "end": "00:00", "setting": setting}


ROOM = {
    "id": 3,
    "name": "Lounge",
    "type": "HEATING",
    "openWindowDetection": {"supported": True, "enabled": True, "timeoutInSeconds": 900},
    "devices": [{"serialNo": "VA9000000001"}],
}


def test_room_maps_every_setting():
    got = cloud.zone_snapshot(
        ROOM,
        [block("MONDAY_TO_SUNDAY", "00:00", 18.0), block("MONDAY_TO_SUNDAY", "22:00", None)],
        {"enabled": True},
        {"terminationCondition": {"type": "TIMER", "durationInSeconds": 3600}},
        {"autoAdjust": False, "setting": {"power": "ON", "temperature": {"celsius": 15.0}}},
    )
    assert got == {
        "id": 3,
        "name": "Lounge",
        "type": "HEATING",
        "blocks": [
            {"day_type": "MONDAY_TO_SUNDAY", "start": "00:00", "temperature_c": 18.0},
            {"day_type": "MONDAY_TO_SUNDAY", "start": "22:00", "temperature_c": None},
        ],
        "open_window": {"enabled": True, "duration_sec": 900},
        "early_start": True,
        "device_overlay_end": {"type": "TIMER", "duration_sec": 3600},
        "away_temperature_c": 15.0,
    }
    assert "VA9000000001" not in json.dumps(got)


def test_room_leaves_out_what_the_cloud_does_not_state():
    auto = {"autoAdjust": True, "setting": {"power": "ON", "temperature": {"celsius": 15.0}}}
    off = {"autoAdjust": False, "setting": {"power": "OFF", "temperature": None}}
    for away in (None, auto, off):
        got = cloud.zone_snapshot({"id": 1, "name": "Hall", "type": "HEATING"}, None, None, None, away)
        assert got == {"id": 1, "name": "Hall", "type": "HEATING", "blocks": []}


def test_hot_water_without_a_temperature_has_no_schedule():
    on = {"dayType": "MONDAY_TO_SUNDAY", "start": "06:00", "setting": {"power": "ON", "temperature": None}}
    got = cloud.zone_snapshot({"id": 0, "name": "Water", "type": "HOT_WATER"}, [on], None, None, None)
    assert got["blocks"] == []


class Reply:
    def __init__(self, status, body):
        self.status, self.body = status, body

    async def __aenter__(self):
        return self

    async def __aexit__(self, *_):
        return False

    async def json(self, content_type=None):
        return self.body


class Session:
    """Answers a request by its URL suffix, and records it."""

    def __init__(self, replies):
        self.replies, self.calls = replies, []

    def request(self, method, url, **kwargs):
        self.calls.append((method, url, kwargs))
        for suffix, reply in self.replies.items():
            if url.endswith(suffix):
                return Reply(*reply)
        return Reply(404, None)


LOGIN = {
    "device_code": "synthetic-device",
    "user_code": "ABC123",
    "verification_uri_complete": "https://login.example/device?code=ABC123",
}


@pytest.mark.asyncio
async def test_client_logs_in_and_only_reads():
    session = Session(
        {
            "/device_authorize": (200, LOGIN),
            "/token": (400, {"error": "authorization_pending"}),
            "/me": (200, {"homes": [{"id": 5, "name": "Home"}]}),
            "/homes/5": (200, {"dateTimeZone": "Europe/Rome"}),
            "/homes/5/zones": (200, [ROOM, {"id": 4, "name": "AC", "type": "AIR_CONDITIONING"}]),
            "/activeTimetable": (200, {"id": 0}),
            "/timetables/0/blocks": (200, [block("MONDAY_TO_SUNDAY", "00:00", 18.0)]),
        }
    )
    client = cloud.CloudClient(session)
    assert await client.start_login() == (LOGIN["verification_uri_complete"], "ABC123")
    with pytest.raises(cloud.CloudLoginPending):
        await client.finish_login()
    session.replies["/token"] = (200, {"access_token": "synthetic-token"})
    await client.finish_login()
    assert await client.homes() == {"5": "Home"}
    snapshot = await client.snapshot("5")
    assert snapshot["timezone"] == "Europe/Rome"
    assert [z["name"] for z in snapshot["zones"]] == ["Lounge"]
    assert {m for m, url, _ in session.calls if "my.tado.com" in url} == {"GET"}


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("reply", "error"),
    [((429, None), cloud.CloudRateLimit), ((500, None), cloud.CloudError), ((401, None), cloud.CloudError)],
)
async def test_client_reports_a_failed_read(reply, error):
    with pytest.raises(error):
        await cloud.CloudClient(Session({"/me": reply})).homes()
