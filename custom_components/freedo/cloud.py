"""Read-only client of the tado cloud for the setup import.

It logs in with the OAuth device code of tado: the user confirms the login on the
tado website, so freedo never sees the password. The access token lives in this
object only, and the refresh token of the answer is dropped. snapshot() returns the
rooms, weekly programs and room settings in the form of POST /api/install/import,
with no personal data.

This module imports nothing from Home Assistant, so the unit tests run without it.
"""

from __future__ import annotations

import asyncio
from typing import Any

import aiohttp

# The public client id that tado documents for third party device logins.
CLIENT_ID = "1bb50063-6b0c-4d11-bd99-387f4a91cc46"
AUTH_URL = "https://login.tado.com/oauth2"
API_URL = "https://my.tado.com/api/v2"


class CloudError(Exception):
    """The tado cloud did not answer as expected."""


class CloudLoginPending(CloudError):
    """The user has not confirmed the login yet."""


class CloudLoginExpired(CloudError):
    """The login was refused or its code ran out."""


class CloudRateLimit(CloudError):
    """The account has no API request left for today."""


class CloudClient:
    """One login and the reads of one import."""

    def __init__(self, session: aiohttp.ClientSession, timeout: float = 20.0) -> None:
        self._session = session
        self._timeout = aiohttp.ClientTimeout(total=timeout)
        self._device_code = ""
        self._token = ""

    async def _call(self, method: str, url: str, **kwargs: Any) -> tuple[int, Any]:
        try:
            async with self._session.request(
                method, url, timeout=self._timeout, **kwargs
            ) as resp:
                try:
                    body = await resp.json(content_type=None)
                except ValueError:
                    body = None
                return resp.status, body
        except (aiohttp.ClientError, asyncio.TimeoutError) as err:
            # The message of an aiohttp error can hold the URL, never the token.
            raise CloudError(f"tado cloud: {type(err).__name__}") from err

    async def start_login(self) -> tuple[str, str]:
        """Ask for a login and return the link to open and its code."""
        status, body = await self._call(
            "POST",
            f"{AUTH_URL}/device_authorize",
            data={"client_id": CLIENT_ID, "scope": "offline_access"},
        )
        if status != 200 or not isinstance(body, dict):
            raise CloudError(f"tado cloud: login HTTP {status}")
        try:
            self._device_code = body["device_code"]
            return body["verification_uri_complete"], body["user_code"]
        except KeyError as err:
            raise CloudError(f"tado cloud: the login answer has no {err}") from err

    async def finish_login(self) -> None:
        """Fetch the access token of a login that the user confirmed."""
        if self._token:
            return
        status, body = await self._call(
            "POST",
            f"{AUTH_URL}/token",
            data={
                "client_id": CLIENT_ID,
                "device_code": self._device_code,
                "grant_type": "urn:ietf:params:oauth:grant-type:device_code",
            },
        )
        body = body if isinstance(body, dict) else {}
        if status == 200 and body.get("access_token"):
            self._token = body["access_token"]
            return
        error = body.get("error")
        if error in ("authorization_pending", "slow_down"):
            raise CloudLoginPending(error)
        if error in ("expired_token", "access_denied", "invalid_grant"):
            raise CloudLoginExpired(error)
        raise CloudError(f"tado cloud: token HTTP {status}")

    async def _get(self, path: str, optional: bool = False) -> Any:
        status, body = await self._call(
            "GET", f"{API_URL}/{path}", headers={"Authorization": f"Bearer {self._token}"}
        )
        if status == 200:
            return body
        if status == 429:
            raise CloudRateLimit("tado cloud: no request left")
        if optional and 400 <= status < 500 and status != 401:
            return None
        raise CloudError(f"tado cloud: HTTP {status}")

    async def homes(self) -> dict[str, str]:
        """The homes of the account, name by id."""
        me = await self._get("me")
        return {str(h["id"]): str(h.get("name") or h["id"]) for h in me.get("homes") or []}

    async def snapshot(self, home: str) -> dict[str, Any]:
        """The rooms of the home, about five requests a room."""
        info = await self._get(f"homes/{home}")
        zones = []
        for zone in await self._get(f"homes/{home}/zones"):
            if zone.get("type") not in ("HEATING", "HOT_WATER"):
                continue
            path = f"homes/{home}/zones/{zone['id']}"
            table = await self._get(f"{path}/schedule/activeTimetable", optional=True)
            blocks = None
            if table:
                blocks = await self._get(
                    f"{path}/schedule/timetables/{table['id']}/blocks", optional=True
                )
            early = overlay = away = None
            if zone["type"] == "HEATING":
                early = await self._get(f"{path}/earlyStart", optional=True)
                overlay = await self._get(f"{path}/defaultOverlay", optional=True)
                away = await self._get(f"{path}/schedule/awayConfiguration", optional=True)
            zones.append(zone_snapshot(zone, blocks, early, overlay, away))
        return {"timezone": info.get("dateTimeZone") or "", "zones": zones}


def _celsius(setting: dict[str, Any] | None) -> float | None:
    """The temperature of a setting, None when it is off."""
    if not setting or setting.get("power") != "ON":
        return None
    return (setting.get("temperature") or {}).get("celsius")


def zone_snapshot(
    zone: dict[str, Any],
    blocks: list[dict[str, Any]] | None,
    early: dict[str, Any] | None,
    overlay: dict[str, Any] | None,
    away: dict[str, Any] | None,
) -> dict[str, Any]:
    """The part of the cloud answers that freedo can use. A setting that the
    cloud does not state stays out, and freedo keeps its own."""
    out: dict[str, Any] = {
        "id": zone["id"],
        "name": zone["name"],
        "type": zone["type"],
        "blocks": [],
    }
    for block in blocks or []:
        setting = block.get("setting") or {}
        celsius = _celsius(setting)
        if celsius is None and setting.get("power") == "ON":
            # Hot water without a temperature control has no value to take over.
            out["blocks"] = []
            break
        out["blocks"].append(
            {"day_type": block["dayType"], "start": block["start"], "temperature_c": celsius}
        )
    if zone["type"] != "HEATING":
        return out
    window = zone.get("openWindowDetection") or {}
    if window.get("supported", True) and "enabled" in window:
        out["open_window"] = {
            "enabled": bool(window["enabled"]),
            "duration_sec": int(window.get("timeoutInSeconds") or 0),
        }
    if early and "enabled" in early:
        out["early_start"] = bool(early["enabled"])
    end = (overlay or {}).get("terminationCondition") or {}
    if end.get("type") in ("MANUAL", "TADO_MODE", "TIMER"):
        out["device_overlay_end"] = {"type": end["type"]}
        if end["type"] == "TIMER":
            out["device_overlay_end"]["duration_sec"] = int(end.get("durationInSeconds") or 0)
    # With the automatic adjustment the cloud picks the away temperature itself.
    if away and not away.get("autoAdjust"):
        celsius = _celsius(away.get("setting"))
        if celsius is not None:
            out["away_temperature_c"] = celsius
    return out
