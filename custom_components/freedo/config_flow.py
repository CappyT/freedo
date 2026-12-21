"""Config flow and options flow of the freedo integration."""

from __future__ import annotations

from collections.abc import Mapping
from datetime import timedelta
import logging
from typing import Any

import voluptuous as vol

from homeassistant.config_entries import (
    ConfigEntry,
    ConfigFlow,
    ConfigFlowResult,
    OptionsFlowWithReload,
)
from homeassistant.const import CONF_HOST, CONF_PORT
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers import area_registry as ar, selector
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.service_info.hassio import HassioServiceInfo

from .api import FreedoAuthError, FreedoClient, FreedoConnectionError, FreedoError
from .cloud import (
    CloudClient,
    CloudError,
    CloudLoginExpired,
    CloudLoginPending,
    CloudRateLimit,
)
from .const import (
    CONF_OUTDOOR_ENTITY,
    CONF_ROOM_TEMP_PAUSED,
    CONF_ROOM_TEMPS,
    CONF_SETPOINT_END_RULE,
    CONF_SETPOINT_END_SEC,
    CONF_TOKEN,
    CONF_WINDOWS,
    DEFAULT_PORT,
    DOMAIN,
)
from .model import (
    OVERLAY_END_DEFAULT_SEC,
    OVERLAY_END_MAX_SEC,
    OVERLAY_END_MIN_SEC,
    ZONE_OVERLAY_RULES,
    FreedoData,
    Zone,
    room_temp_paused,
    room_temp_zones,
    setpoint_end_rule,
    window_zones,
)
from .rooms import (
    SOURCE_SENSOR,
    async_set_source,
    async_set_zone_area,
    current_source,
    opening_sensors,
    short_names,
    source_choices,
    zone_area,
)

_LOGGER = logging.getLogger(__name__)

# The field of the step Rooms, and the fields of the page of a room.
CONF_ROOM = "room"
# The field of the step that chooses the home of an import.
CONF_HOME = "home"
CONF_AREA = "area"
CONF_SOURCE = "temperature_source"
# The choice of the step Rooms that ends the options.
ROOM_DONE = "done"

_TOKEN_SELECTOR = selector.TextSelector(
    selector.TextSelectorConfig(type=selector.TextSelectorType.PASSWORD)
)


async def _validate(hass: HomeAssistant, host: str, port: int, token: str) -> str | None:
    """Return an error key, or None when the daemon accepts the token."""
    client = FreedoClient(async_get_clientsession(hass), host, port, token)
    try:
        await client.home()
    except FreedoAuthError:
        return "invalid_auth"
    except FreedoConnectionError:
        return "cannot_connect"
    except FreedoError:
        _LOGGER.exception("Unexpected answer from freedo at %s:%s", host, port)
        return "unknown"
    return None


def _cell(text: str) -> str:
    return text.replace("|", "\\|")


def _week(programs: list[dict[str, Any]] | None) -> str:
    """The lowest and the highest temperature of a weekly program, "-" without
    one. A form cannot translate a run-time text, so it holds numbers only."""
    temps = [e["setpoint_c"] for p in programs or [] for e in p["entries"] if e["enabled"]]
    if not temps:
        return "-"
    low, high = min(temps), max(temps)
    return f"{low:g} °C" if low == high else f"{low:g} - {high:g} °C"


class FreedoConfigFlow(ConfigFlow, domain=DOMAIN):
    VERSION = 1

    _discovered: dict[str, Any]

    async def async_step_hassio(
        self, discovery_info: HassioServiceInfo
    ) -> ConfigFlowResult:
        """The freedo add-on announces its host, port and token."""
        config = discovery_info.config
        self._discovered = {
            CONF_HOST: config[CONF_HOST],
            CONF_PORT: int(config[CONF_PORT]),
            CONF_TOKEN: config.get(CONF_TOKEN, ""),
        }
        # The beta add-on has the host of the stable one plus "-beta". Both
        # serve the same plant, so they share the id and the entry follows the
        # add-on that started last.
        await self.async_set_unique_id(
            f"{self._discovered[CONF_HOST].removesuffix('-beta')}:{self._discovered[CONF_PORT]}"
        )
        self._abort_if_unique_id_configured(updates=self._discovered)
        return await self.async_step_hassio_confirm()

    async def async_step_hassio_confirm(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        errors: dict[str, str] = {}
        if user_input is not None:
            error = await _validate(
                self.hass,
                self._discovered[CONF_HOST],
                self._discovered[CONF_PORT],
                self._discovered[CONF_TOKEN],
            )
            if error is None:
                return self.async_create_entry(title="freedo", data=self._discovered)
            errors["base"] = error
        return self.async_show_form(step_id="hassio_confirm", errors=errors)

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        errors: dict[str, str] = {}
        if user_input is not None:
            host = user_input[CONF_HOST].strip()
            port = int(user_input[CONF_PORT])
            token = user_input.get(CONF_TOKEN, "")
            await self.async_set_unique_id(f"{host}:{port}")
            self._abort_if_unique_id_configured()
            error = await _validate(self.hass, host, port, token)
            if error is None:
                return self.async_create_entry(
                    title=f"freedo {host}",
                    data={CONF_HOST: host, CONF_PORT: port, CONF_TOKEN: token},
                )
            errors["base"] = error
        schema = vol.Schema(
            {
                vol.Required(CONF_HOST): str,
                vol.Required(CONF_PORT, default=DEFAULT_PORT): vol.All(
                    vol.Coerce(int), vol.Range(min=1, max=65535)
                ),
                vol.Optional(CONF_TOKEN, default=""): _TOKEN_SELECTOR,
            }
        )
        return self.async_show_form(
            step_id="user",
            data_schema=self.add_suggested_values_to_schema(schema, user_input),
            errors=errors,
        )

    async def async_step_reauth(
        self, entry_data: Mapping[str, Any]
    ) -> ConfigFlowResult:
        return await self.async_step_reauth_confirm()

    async def async_step_reauth_confirm(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        errors: dict[str, str] = {}
        entry = self._get_reauth_entry()
        if user_input is not None:
            token = user_input.get(CONF_TOKEN, "")
            error = await _validate(
                self.hass, entry.data[CONF_HOST], entry.data[CONF_PORT], token
            )
            if error is None:
                return self.async_update_reload_and_abort(
                    entry, data_updates={CONF_TOKEN: token}
                )
            errors["base"] = error
        return self.async_show_form(
            step_id="reauth_confirm",
            data_schema=vol.Schema({vol.Optional(CONF_TOKEN, default=""): _TOKEN_SELECTOR}),
            errors=errors,
        )

    @staticmethod
    @callback
    def async_get_options_flow(config_entry: ConfigEntry) -> FreedoOptionsFlow:
        return FreedoOptionsFlow()


class FreedoOptionsFlow(OptionsFlowWithReload):
    """A menu of two branches. Rooms lists the heating zones, each with what it
    uses, and opens the page of one: area, temperature source and window
    sensors. A page writes its room on submit, with no reload, and
    returns to the list. Outdoor maps the outdoor temperature sensor and
    reloads the entry. Cloud imports rooms, schedules and settings of a tado
    account. The login ends with the flow: nothing of it is stored."""

    def __init__(self) -> None:
        self._room = 0
        self._cloud: CloudClient | None = None
        self._cloud_login = {"url": "", "code": ""}
        self._homes: dict[str, str] = {}
        self._snapshot: dict[str, Any] = {}
        self._preview: dict[str, Any] = {}

    async def async_step_init(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        return self.async_show_menu(step_id="init", menu_options=["rooms", "outdoor", "changes", "cloud"])

    async def async_step_changes(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """The end rule of a room temperature that a standard climate action
        sets, as a thermostat card does. That action carries no end rule."""
        options = self.config_entry.options
        errors: dict[str, str] = {}
        if user_input is not None:
            rule = user_input[CONF_SETPOINT_END_RULE]
            saved = {
                k: v
                for k, v in options.items()
                if k not in (CONF_SETPOINT_END_RULE, CONF_SETPOINT_END_SEC)
            }
            saved[CONF_SETPOINT_END_RULE] = rule
            if rule == "timer":
                length = user_input.get(CONF_SETPOINT_END_SEC)
                seconds = int(timedelta(**length).total_seconds()) if length else 0
                if OVERLAY_END_MIN_SEC <= seconds <= OVERLAY_END_MAX_SEC:
                    saved[CONF_SETPOINT_END_SEC] = seconds
                else:
                    errors[CONF_SETPOINT_END_SEC] = "timer_length"
            if not errors:
                return self.async_create_entry(data=saved)
        rule, seconds = setpoint_end_rule(
            options.get(CONF_SETPOINT_END_RULE), options.get(CONF_SETPOINT_END_SEC)
        )
        schema = vol.Schema(
            {
                vol.Required(CONF_SETPOINT_END_RULE): selector.SelectSelector(
                    selector.SelectSelectorConfig(
                        options=list(ZONE_OVERLAY_RULES),
                        translation_key="overlay_end_rule",
                        mode=selector.SelectSelectorMode.LIST,
                    )
                ),
                vol.Optional(CONF_SETPOINT_END_SEC): selector.DurationSelector(
                    selector.DurationSelectorConfig(enable_day=True)
                ),
            }
        )
        length = seconds or OVERLAY_END_DEFAULT_SEC
        return self.async_show_form(
            step_id="changes",
            data_schema=self.add_suggested_values_to_schema(
                schema,
                user_input
                or {
                    CONF_SETPOINT_END_RULE: rule,
                    CONF_SETPOINT_END_SEC: {
                        "days": length // 86400,
                        "hours": length % 86400 // 3600,
                        "minutes": length % 3600 // 60,
                        "seconds": length % 60,
                    },
                },
            ),
            errors=errors,
        )

    async def async_step_cloud(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Show the login link, and go on once the user confirmed it there."""
        if self._loaded_data() is None:
            return self.async_abort(reason="not_loaded")
        errors: dict[str, str] = {}
        if self._cloud is not None and user_input is not None:
            try:
                await self._cloud.finish_login()
                self._homes = await self._cloud.homes()
                if not self._homes:
                    return self.async_abort(reason="cloud_no_room")
                if len(self._homes) > 1:
                    return await self.async_step_cloud_home()
                return await self._read_home(next(iter(self._homes)))
            except CloudLoginPending:
                errors["base"] = "cloud_pending"
            except CloudLoginExpired:
                self._cloud = None
                errors["base"] = "cloud_expired"
            except CloudRateLimit:
                return self.async_abort(reason="cloud_rate_limit")
            except CloudError as err:
                _LOGGER.warning("Import: %s", err)
                errors["base"] = "cloud_failed"
        return await self._cloud_login_form(errors)

    async def _cloud_login_form(self, errors: dict[str, str]) -> ConfigFlowResult:
        """Show the link of the open login, or of a new one."""
        if self._cloud is None:
            cloud = CloudClient(async_get_clientsession(self.hass))
            try:
                url, code = await cloud.start_login()
            except CloudError as err:
                _LOGGER.warning("Import: %s", err)
                return self.async_abort(reason="cloud_unreachable")
            self._cloud = cloud
            self._cloud_login = {"url": url, "code": code}
        return self.async_show_form(
            step_id="cloud",
            data_schema=vol.Schema({}),
            errors=errors,
            description_placeholders=self._cloud_login,
        )

    async def async_step_cloud_home(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        if user_input is not None:
            try:
                return await self._read_home(user_input[CONF_HOME])
            except CloudRateLimit:
                return self.async_abort(reason="cloud_rate_limit")
        homes = [selector.SelectOptionDict(value=i, label=n) for i, n in self._homes.items()]
        schema = vol.Schema(
            {
                vol.Required(CONF_HOME): selector.SelectSelector(
                    selector.SelectSelectorConfig(
                        options=homes, mode=selector.SelectSelectorMode.LIST
                    )
                )
            }
        )
        return self.async_show_form(step_id="cloud_home", data_schema=schema)

    async def _read_home(self, home: str) -> ConfigFlowResult:
        """Read the home and let the daemon say what an import would write. The login
        ends with the read, so after a failed one the user logs in again."""
        assert self._cloud is not None
        cloud, self._cloud = self._cloud, None
        try:
            self._snapshot = await cloud.snapshot(home)
        except CloudRateLimit:
            raise
        except CloudError as err:
            _LOGGER.warning("Import: %s", err)
            return await self._cloud_login_form({"base": "cloud_read_failed"})
        if not self._snapshot["zones"]:
            return self.async_abort(reason="cloud_no_room")
        client = self.config_entry.runtime_data.client
        try:
            self._preview = await client.preview_import(self._snapshot)
        except FreedoError as err:
            return self._import_refused(err)
        return await self.async_step_cloud_rooms()

    def _import_refused(self, err: FreedoError) -> ConfigFlowResult:
        _LOGGER.warning("Import refused: %s", err)
        return self.async_abort(reason="cloud_refused", description_placeholders={"error": str(err)})

    async def async_step_cloud_rooms(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Choose the rooms. A new room is ticked. A room that freedo has already
        is not, because the import replaces its schedule and settings."""
        errors: dict[str, str] = {}
        if user_input is not None:
            chosen = set(user_input[CONF_ROOM])
            zones = [z for z in self._snapshot["zones"] if str(z["id"]) in chosen]
            if zones:
                runtime = self.config_entry.runtime_data
                try:
                    await runtime.client.run_import({**self._snapshot, "zones": zones})
                except FreedoError as err:
                    return self._import_refused(err)
                await runtime.coordinator.async_refresh()
                return self.async_abort(
                    reason="cloud_done",
                    description_placeholders={"rooms": ", ".join(z["name"] for z in zones)},
                )
            errors[CONF_ROOM] = "cloud_choose"
        data = self._loaded_data()
        rows, options, new = [], [], []
        for zone in self._preview["zones"]:
            declared = data.zones.get(zone["number"]) if data is not None else None
            target = declared.name if declared is not None and not zone["create"] else "-"
            rows.append(f"| {_cell(zone['name'])} | {_cell(target)} | {_week(zone['programs'])} |")
            options.append(selector.SelectOptionDict(value=str(zone["id"]), label=zone["name"]))
            if zone["create"]:
                new.append(str(zone["id"]))
        schema = vol.Schema(
            {
                vol.Required(CONF_ROOM, default=new): selector.SelectSelector(
                    selector.SelectSelectorConfig(
                        options=options, multiple=True, mode=selector.SelectSelectorMode.LIST
                    )
                )
            }
        )
        return self.async_show_form(
            step_id="cloud_rooms",
            data_schema=schema,
            errors=errors,
            description_placeholders={"rooms": "\n".join(rows)},
        )

    async def async_step_outdoor(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        options = self.config_entry.options
        if user_input is not None:
            saved = {k: v for k, v in options.items() if k != CONF_OUTDOOR_ENTITY}
            if user_input.get(CONF_OUTDOOR_ENTITY):
                saved[CONF_OUTDOOR_ENTITY] = user_input[CONF_OUTDOOR_ENTITY]
            return self.async_create_entry(data=saved)
        schema = vol.Schema(
            {
                vol.Optional(CONF_OUTDOOR_ENTITY): selector.EntitySelector(
                    selector.EntitySelectorConfig(domain="sensor")
                )
            }
        )
        return self.async_show_form(
            step_id="outdoor",
            data_schema=self.add_suggested_values_to_schema(
                schema, {CONF_OUTDOOR_ENTITY: options.get(CONF_OUTDOOR_ENTITY)}
            ),
        )

    def _loaded_data(self) -> FreedoData | None:
        runtime = getattr(self.config_entry, "runtime_data", None)
        return runtime.coordinator.data if runtime is not None else None

    async def async_step_rooms(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """The heating rooms to choose from, and a table of what each uses. A
        flow does not know the language of its user: the frontend translates
        the form. So the run-time texts hold names and numbers only, and the
        words are in the description and in the selector translation."""
        data = self._loaded_data()
        if data is None:
            return self.async_abort(reason="not_loaded")
        zones = data.heating_zones()
        if not zones:
            return self.async_abort(reason="no_heating_zone")
        if user_input is not None:
            if user_input[CONF_ROOM] == ROOM_DONE:
                # The pages saved the options already, so nothing reloads.
                return self.async_create_entry(data=dict(self.config_entry.options))
            self._room = int(user_input[CONF_ROOM])
            return await self.async_step_room()
        options = [
            selector.SelectOptionDict(value=str(z.number), label=z.name) for z in zones
        ]
        options.append(selector.SelectOptionDict(value=ROOM_DONE, label=ROOM_DONE))
        schema = vol.Schema(
            {
                vol.Required(CONF_ROOM, default=ROOM_DONE): selector.SelectSelector(
                    selector.SelectSelectorConfig(
                        options=options,
                        # It translates the choice done. A room has no
                        # translation and keeps its name.
                        translation_key="room_choice",
                        mode=selector.SelectSelectorMode.LIST,
                    )
                )
            }
        )
        return self.async_show_form(
            step_id="rooms",
            data_schema=schema,
            description_placeholders={
                "rooms": "\n".join(self._room_row(data, z) for z in zones)
            },
        )

    def _room_row(self, data: FreedoData, zone: Zone) -> str:
        """The row of a room in the table of the step Rooms: its name, its
        area, its temperature source and the number of its window sensors."""
        entry = self.config_entry
        area_id = zone_area(self.hass, entry.entry_id, zone.number)
        area = ar.async_get(self.hass).async_get_area(area_id) if area_id else None
        current = current_source(entry, data, zone)
        source = next(
            (
                label
                for kind, target, label in source_choices(self.hass, entry, data, zone, area_id)
                if (kind, target) == current
            ),
            None,
        )
        windows = window_zones(entry.options.get(CONF_WINDOWS) or {}).get(zone.number, [])
        cells = [zone.name, area.name if area else "-", source or "-", str(len(windows))]
        return "| " + " | ".join(cell.replace("|", "\\|") for cell in cells) + " |"

    async def async_step_room(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """The page of one room. It writes the room on submit and returns to
        the list."""
        data = self._loaded_data()
        zone = data.zones.get(self._room) if data is not None else None
        if zone is None:
            return self.async_abort(reason="not_loaded")
        errors: dict[str, str] = {}
        if user_input is not None:
            if await self._apply_room(data, zone, user_input):
                # A poll shows the new source in the list, sends the new area
                # to the daemon and updates the repair issue now.
                await self.config_entry.runtime_data.coordinator.async_refresh()
                return await self.async_step_rooms()
            errors["base"] = "write_failed"
        return self._room_form(data, zone, errors)

    def _room_form(
        self, data: FreedoData, zone: Zone, errors: dict[str, str]
    ) -> ConfigFlowResult:
        entry = self.config_entry
        area_id = zone_area(self.hass, entry.entry_id, zone.number)
        if area_id is None:
            # A zone with no area starts from the area of the same name.
            match = ar.async_get(self.hass).async_get_area_by_name(zone.name)
            area_id = match.id if match else None
        fields: dict[Any, Any] = {vol.Optional(CONF_AREA): selector.AreaSelector()}
        sources = [
            selector.SelectOptionDict(value=f"{kind}:{target}", label=label)
            for kind, target, label in source_choices(self.hass, entry, data, zone, area_id)
        ]
        if sources:
            current = current_source(entry, data, zone)
            key = (
                vol.Required(CONF_SOURCE, default=":".join(current))
                if current is not None
                else vol.Optional(CONF_SOURCE)
            )
            fields[key] = selector.SelectSelector(
                selector.SelectSelectorConfig(
                    options=sources, mode=selector.SelectSelectorMode.DROPDOWN
                )
            )
        fields[vol.Optional(CONF_WINDOWS)] = self._window_selector(data, zone, area_id)
        windows = window_zones(entry.options.get(CONF_WINDOWS) or {}).get(zone.number, [])
        return self.async_show_form(
            step_id="room",
            data_schema=self.add_suggested_values_to_schema(
                vol.Schema(fields), {CONF_AREA: area_id, CONF_WINDOWS: windows}
            ),
            errors=errors,
            description_placeholders={"room": zone.name},
        )

    def _window_selector(self, data: FreedoData, zone: Zone, area_id: str | None) -> Any:
        """The window and door sensors, the ones in area_id first. A sensor of
        another room names that room in square brackets: an entity selector
        cannot label an option, so the list is a select of entity ids. A mapped sensor without
        such a device class stays a choice. With no sensor at all it is the
        entity selector."""
        areas = ar.async_get(self.hass)
        mapped = {
            entity_id: number
            for number, entities in window_zones(
                self.config_entry.options.get(CONF_WINDOWS) or {}
            ).items()
            for entity_id in entities
        }

        def option(entity_id: str, label: str) -> selector.SelectOptionDict:
            other = data.zones.get(mapped.get(entity_id, zone.number))
            if other is not None and other.number != zone.number:
                label = f"{label} [{other.name}]"
            return selector.SelectOptionDict(value=entity_id, label=label)

        near: list[selector.SelectOptionDict] = []
        far: list[selector.SelectOptionDict] = []
        known = set()
        sensors = opening_sensors(self.hass)
        names = short_names(self.hass, [state for state, _ in sensors])
        for state, sensor_area in sensors:
            known.add(state.entity_id)
            name = names[state.entity_id]
            if area_id is not None and sensor_area == area_id:
                near.append(option(state.entity_id, name))
                continue
            area = areas.async_get_area(sensor_area) if sensor_area else None
            far.append(option(state.entity_id, f"{name}, {area.name}" if area else name))
        for entity_id in sorted(mapped.keys() - known):
            state = self.hass.states.get(entity_id)
            near.append(option(entity_id, state.name if state else entity_id))
        if not near and not far:
            return selector.EntitySelector(
                selector.EntitySelectorConfig(domain="binary_sensor", multiple=True)
            )
        return selector.SelectSelector(
            selector.SelectSelectorConfig(
                options=near + far, multiple=True, mode=selector.SelectSelectorMode.DROPDOWN
            )
        )

    async def _apply_room(
        self, data: FreedoData, zone: Zone, user_input: dict[str, Any]
    ) -> bool:
        """Write what the page changes in one zone: the temperature source, the
        area and the window sensors. False when the daemon refuses the source."""
        entry = self.config_entry
        runtime = entry.runtime_data
        kind, _, target = (user_input.get(CONF_SOURCE) or "").partition(":")
        if (kind, target) == current_source(entry, data, zone) and (
            kind == SOURCE_SENSOR
            or zone.number in room_temp_paused(entry.options.get(CONF_ROOM_TEMP_PAUSED) or [])
            or zone.number not in room_temp_zones(entry.options.get(CONF_ROOM_TEMPS) or {})
        ):
            # The page shows the source in use. A mapped sensor that is not in
            # use, because a device owns the room, still sends readings: the
            # device choice pauses it, so the sensor does not come back unseen.
            kind = ""
        try:
            if kind:
                await async_set_source(self.hass, entry, zone.number, kind, target)
        except FreedoError as err:
            _LOGGER.warning("Change of zone %s refused: %s", zone.number, err)
            return False
        async_set_zone_area(
            self.hass, entry.entry_id, data, zone.number, user_input.get(CONF_AREA) or None
        )
        chosen = list(user_input.get(CONF_WINDOWS) or [])
        windows = dict(entry.options.get(CONF_WINDOWS) or {})
        own = window_zones(windows).get(zone.number, [])
        if sorted(chosen) != own:
            # A sensor of another room moves to this one.
            kept = {e: z for e, z in windows.items() if e not in own and e not in chosen}
            kept.update(dict.fromkeys(chosen, zone.number))
            self.hass.config_entries.async_update_entry(
                entry, options={**entry.options, CONF_WINDOWS: kept}
            )
            runtime.windows.async_remap()
        return True
