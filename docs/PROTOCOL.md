# Protocol facts

This file records what is known about the radio protocol of the supported devices and
how freedo uses it. It is the reference for developers.

Sources, in order of trust: physical captures, device firmware, the code, this file.
When two sources disagree, the higher one wins. A statement here that no capture or
firmware read supports says so.

The captures behind these facts are passive recordings of a commercial coordinator
that drives a real plant. They are not part of the repository, because they hold
device identifiers and keys. The text names them by what they show:

- the heat-demand capture: a long passive recording with heat demand, overlays and offset;
- the app capture: a recording made while a person drove the commercial app;
- the away capture: a recording of home and away switches with away temperatures;
- the overlay capture: a recording of the five overlay end rules set through the cloud API;
- the pairing capture: a recording of two valves that join the network;
- the long watch captures: recordings of many hours with firmware transfers;
- the 15-minute aligned capture: a recording of burner cycles.
- the sensor trace: a decoded and redacted recording of a wireless temperature sensor on a
  third-party coordinator, from issue #7.

Test names in parentheses point to the code that guards a statement. Firmware names and
addresses come from a static reading of the device images. They support a statement
and are not an interface.

### Heat demand chain

Tags `6340` and `6400` never appear on air. The reporter election travels in
`d/config` tag `015e` = `[role bitmask][zone id]`. A reporter reads `0d0a`
(role `0x0d`). A plain member reads `0x05`, so bit 3 marks the elected member.
Tag `6060` is the zone to circuit binding. It lives in `h/<home>/z/N/config`,
not in `z/s`.

The wall thermostat reads each role bit of `015e` as follows (thermostat nRF52). No role bit
makes it a sensor only. It sends its own temperature as `4060|<zone>` only for the zone it
controls (0x31d78). It also sends `012d` and `012e` in `d/<serial>/sen` (0x202a0). That report
and its call site (0xec96) read no role bit.

- Bit 3 with zone type 1: it acts on the zone. It observes `/z/N/s` (0x11688), PUTs or DELETEs
  `/z/N/overlay` (0x11a94) and `/z/N/ow` (0x11930), and reads `/sched` (0x291f8).
- Bit 1 without bit 3: a fallback member with an observe slot (0x236c6, 0x28da0).
- `(role & 0xc) == 4`: it subscribes to reports (0x31e20).
- Bit 0: the record is the device's own heating or hot water zone (0x24496).

The chain:

- The valve computes `40a0`.
- The valve publishes it on `h/<home>/z/N/act`. The zone owner also sends it to
  the wall thermostat in a 75-byte `2.05`: the notification of the thermostat's
  observe of the owner's `z/p`.
- The thermostat aggregates it into `h/<home>/c/1/act` (`4080` circuit demand,
  `2090` heat active).
- The thermostat pushes `z/cpe?lid=N` with `4160` (heat percent, the same
  circuit value for all zones).
- The thermostat drives the boiler and reports `h/<home>/hvac/mon`.

A valve stores zone attribute `4160` as min(v, 100), default 100 (@0x2f610). It scales the zone
value `40a0` before it publishes it as `4080|c`: out = min(in * 100 / div, 100), where div is the
stored `4160` (@0x2f4a4, caller @0x2f4dc). The scaling runs only when `d/config` tag `0298` is
not 0. A divisor of 0 passes the value through. The scaling is skipped when the valve flag byte at
0x20008790 is set: the valve then publishes the value as `4080|c` and `4140|c` unscaled. The
meaning of that flag is unproven.

The thermostat takes the demand of a zone from the owner alone. `zone_to_circuit_demand_update`
(thermostat 0x2debc) aggregates the circuit demand from the `40a0` of the owner's `z/p`
observe notifications, and from a member's `PUT z/p` when the thermostat is itself the
owner. It never consumes a member's `h/<home>/z/N/act`. The observe works this way:

- `coap_observe_manager_fsm`@0x28df4 sends a CON GET of the URI in tag `6040` of the zone
  document, with a fresh token of up to 8 bytes and an empty Observe option (option 6, value
  0: register).
- `coap_uri_parse`@0x1d920 takes a path of at most 4 characters (`/z/p`) and a path and
  query of at most 9. A URI with `?lid=N` fails to parse, and the GET never goes out.
  `coap_msg_set_uri_path`@0x22e26 strips the leading slash and sends the rest as one Uri-Path
  option, so an inner `/` stays inside that option.
- `coap_sub_add`@0x218ac stores the path in a field of 5 bytes, so the path with its slash has
  at most 4 characters. It calls `coap_sub_remove_match`@0x21850, which frees every
  subscription with the same peer and port whose stored path is a prefix of the new path
  (`memcmp` over the stored length, static analysis). The thermostat has one observe slot per
  zone (11 slots). When several zones name the same URI, each registration deletes the one
  before, and the other slots lapse into their fallback and register again in a loop (seen on
  the plant with zones 1, 3 and 8). With the coordinator as owner, freedo writes a path of its own
  in `6040` of each owned zone: `/z<NN>`, `N` in two digits (`/z01`, `/z08`, `/z10`). No such path
  starts with another, so no registration frees the entry of another zone. With `N` of no leading
  zero (`/z1`, `/z10`), each registration of `/z10` freed the entry of `/z1`: zone N (1 to 9)
  collided with the zones N0 to N9. Seen on a plant with zones 1 and 10 on 2026-12-03: after each
  reload of the observe table the thermostat registered `/z1`, then `/z10` 30 s later, answered the
  next notification of zone 1 with an RST, and registered `/z1` again 30 minutes later. A
  registration of `/z1` does not free `/z10`: the compare runs over the 4 bytes of the stored
  `/z10`. On the same day and plant, with the two-digit form, the thermostat registered `/z01`,
  `/z02`, `/z03`, `/z05`, `/z08` and `/z10` in 30 s and took the notifications of each zone after
  that, with no RST. `coap_uri_parse`@0x1d920 reads no character of the path. On 2026-12-02 the
  two-digit form failed in two runs on that plant: the thermostat registered `/z08` and `/z10` and
  never the other four. Those runs used a bridge that damaged weak frames (see "Weak frames and the
  RX FIFO read"), and the thermostat is the weakest device of that plant, at -88 dBm. That the
  damage was the cause is not proven. A request can use both forms, and the legacy `z/p` with no
  query stays an accepted request for a thermostat that holds an older document.
- A notification matches its subscription by token alone (`coap_sub_find_by_token`@0x2181c).
  `coap_sub_notify_dispatch`@0x21930 drops a notification whose Observe value equals the last
  one and accepts a lower one, so each notification of a registration needs a new value.
- Of the notification body the thermostat stores the tags `4060` and `40a0` to the zone of
  the slot. It ignores `0135`. The circuit demand is the maximum over the zones
  (`zone_to_circuit_demand_update`@0x2debc).
- `coap_observe_config_load`@0x28d24 calls `coap_observe_table_reset` and resets all 11
  slots. Every zone registers again and stays in its fallback until its first notification.
  On the plant the reload follows a `2.05` of `d/config` only. The hourly check that reads a
  changed zone document under an unchanged `d/config` (`2.03`) leaves each slot on the
  endpoint it registered on.
- The thermostat also serves `PUT z/p?lid=N` (`coap_res_zone_meas_put`@0x2d3ec). It stores
  `4060` and `40a0` for zone `lid` and answers `2.05` with `62a0`. It does not touch the
  observe slots. Whether the slot index and `lid` name the same zone is not readable
  statically.
- `coap_observe_notify_handler`@0x29048 takes a 2.xx that carries the Observe option as a
  notification. It parses the body, sets the deadline of the slot to the Max-Age plus 15 s
  (60 s with no Max-Age), and the zone leaves its fallback.
- A 2.xx with no Observe option ends the observation. The handler does not parse the body,
  the zone goes to its fallback, hold or frost (`zone_mode_validate`@0x31498,
  `zone_demand_apply`@0x316cc), and the thermostat GETs again about every 121 s, with no
  end. On the plant (2026-10-26, coordinator as owner of one zone, plain `2.05` answers) the
  GET came back every two minutes, and the thermostat held 100 % for 25 minutes.
- When the deadline lapses, the thermostat only GETs again under a new token. The demand it
  stored stays until a new notification arrives.
- A notification under a token that the thermostat does not hold gets an empty RST with the
  MID of the notification (`coap_sub_notify_dispatch`@0x21930, `coap_send_simple_response`@0x21770).
  This path changes no state. No other path of the thermostat sends such an RST. On the plant
  the logs hold 56 of them, each for a notification under a dead token.
- A slot waits for its registration in two states with no timeout (5 and 9). Only the callback
  of the answer moves it (`coap_observe_notify_handler`@0x29048). One registration runs at a time:
  a slot sends only when `busy` (0x2000656c) is free or its own, else it waits 120 s. When
  another slot frees the entry of a slot in state 5 or 9 (a stale handle at expiry, or the
  prefix match above), the callback never comes. That slot stays in the state. If `busy` names
  it, no slot registers again. The thermostat has no retry counter and no give-up path. The
  fallback report `6400` does not follow: a subscription that another slot freed writes none.
  The block itself is an inference from the code. The logs show its effect: a boiler that
  ignored the rooms of a thermostat for 19 hours.
- Two things clear this state. A `d/config` answer with a body (`2.05`) reaches
  `config_report_response_handle`@0x1e4b4, which raises attribute 0x16c, and
  `coap_observe_config_load` frees all entries and sets `busy` free. A reboot does the same
  (init). A `2.03` returns before that. No message from freedo clears a lost slot: its token is
  unknown to the thermostat and no transaction is open. The thermostat may GET `d/config`
  again at its next hourly check. The time of that GET after a trigger is not readable
  statically.
- The thermostat reads `h/<home>/z/N/config` again, a conditional GET with the ETag, after
  each of its `d/config` polls: hourly, or within seconds after a write to its own
  `d/config`. It accepts the coordinator as owner.

As owner, freedo answers the registering GET with an ACK `2.05` that carries Observe (a
sequence number above 0) and Max-Age 1800, and registers the requester and its token for the
zone. A new registration of the same requester for the same zone replaces the old one, and
drops the notifications of the old token that wait in the queue. After that it sends a NON `2.05`
under that token, with the next sequence number, Max-Age 1800 and the measure, each time the
measure changes and at least every 10 minutes. A GET with no Observe option gets the plain
`2.05` with Max-Age 1800. A change of the owner sends the thermostat that is the heat source
of the zone its re-read trigger (`TestZoneMeasureObserve`, `TestOwnerChangeRereadsHeatSource`).

freedo keeps the MID, zone and token of the last 16 notifications that it queued to each
requester, no older than 15 minutes. It records a notification when it queues it, so a
notification that a newer one superseded in the queue also takes one of the 16 places. An
empty RST (type RST, code 0.00) from that requester with one of these MIDs, while the observer
of that zone still holds that token, marks the observer lost. A lost observer gets no
notification, and its queued notifications that are not on the air are dropped. An RST for an
older token, a MID that freedo did not queue, or from another node changes nothing. A new
registration clears the lost mark. The daemon log and the API show both changes (see
[OPERATION.md](OPERATION.md#lost-zone-observations)).

The thermostat matches a notification by its token alone (`coap_sub_find_by_token`). Its
tokens are one byte, and they start again at `01` after a reboot. A notification of zone A
under a token that the thermostat now uses for zone B is taken as the measure of zone B, with
no RST. So when a requester registers a zone under a token, freedo marks lost each observer
of that requester for another zone that still holds that token, and drops its queued
notifications that are not on the air. The observer of the other zone stays lost until its
zone registers again (`TestRegistrationUnderHeldTokenMarksOtherZoneLost`).

A thermostat learns a changed `6040` path through its `d/config`. The ETag of that document
hashes the `6040` endpoints of the zones that the thermostat serves (`measureETagInput`). When
an endpoint changes, the rebuilt document has another ETag than the stored one, and freedo
queues the re-read trigger (an empty `PUT d/config`) as for any moved ETag
(`TestRestoreWithOtherETagQueuesRereadForOwnedZone`). The thermostat GETs `d/config` with its
old ETag, gets `2.05`, and reloads its observe table. Its slots then register on the new
paths. Without the trigger the same `2.05` follows its next hourly check. A read of the zone
document alone does not move the slots.

Tag `2040` never appears in these frames.

`tado/demand.go` models the chain and `tado.Snapshot.Zones` exposes it. The
three phantom tags survive only as opt-in commissioning fields of
`SetpointCoAP`. `tado/config.go` accepts a zone that elects no reporter.

### Setpoint write path

A VA01 on firmware 54.20 answers a setpoint PUT with `2.05 Content` instead of
`2.04 Changed`. The ACK matches the MID and the token and carries no body, and the
valve applies the write. freedo accepts `2.04` and `2.05` for every setpoint write,
whatever the model or the firmware. Other codes keep their handling.

Every `z/s?id=N` write that the coordinator authors is a CoAP CON 0.03. It has
Uri-Port `ffff`, Content-Format 42 and a token of 1 to 8 random bytes. The
token length has no meaning. The body holds the tags in the order
`6160 6180 6020 61e0 [6200] 6240 [6260] [6280] 62e0 [6440]`. The bracketed
tags are optional. Tag `6180` reads 0 in every frame.

Home and away is one state of the whole home. Tag `6160` carries it (1 home, 2
away). Tags `61e0` and `6200` carry the setpoint that the zone follows while
`6240=0`. At home, every write carries `61e0=1` and `6200`, the return to
schedule included. `6200` is the setpoint that the weekly program holds at that
moment (20.00 C on a room zone and 55.00 C on the hot water zone in the
captures). The switch to home writes all seven zones within 23 s. It leaves
the overlay tags as they were.

In away, a room zone follows its away temperature. This is a setting of each
zone: the app writes `awayConfiguration` with `minimumAwayTemperature`, 5..25 C,
default 5 C. Above the default, the zone writes `61e0=1` and the temperature in
`6200`, in the same tag order as at home. At the default, it writes `61e0=0` and
no `6200`: it is off in away. The device needs no away-specific tag. The away
capture (cloud coordinating, passive receive, away temperatures 12, 15 and 18 C
on three zones, the other room zones at the default) shows:

- The switch to away writes one frame per zone: all seven within about 20 s, and
  a sleeping valve later. A room zone with no overlay gets
  `6160=2 6180=0 6020 61e0 [6200] 6240=0 62e0 6440=0001`. The device then
  re-reads `z/s?lid=N` and gets the same head.
- The switch to home writes `6160=1 61e0=1 6200=<program> 6240=0 62e0 6440=0001`
  to the same zones.
- An away temperature change while away writes that zone alone, within 2 s, with
  the same head and the new `6200` (`6440=0001` included). The same change at
  home puts nothing on air.
- The room zone with an away temperature of 18 C carries no `6440` in either
  direction. Its program setpoint also reads 18.00 C, so both writes keep it on
  at 18.00 C. The other five room zones carry `6440`.
- The circuit lead zone target on `h/<home>/c/1/act` reads 20.00 C at home and
  18.00 C in away, the highest away temperature of the capture.

The app capture holds the switch to home of zones that carry a manual overlay at
5.00 C (`6240=2 6260=1 6280=500`, no `6440`). The return restates that slot as it
was. A room zone whose overlay the user cancelled in away reads and takes
`6160=2 61e0=0 6240=0` with no `6260` or `6280`. A capture of 2026-12-03 holds a
room overlay set in away: `6160=2 6180=0 6020=1 61e0=0 6240=2 6260=1 6280=<target>
62e0=0 6440=0001`, with no `6200`. At the switch to home the cloud wrote that zone
`6160=1 61e0=1 6200=<program> 6240=2 6260=1 6280=<target>` with no `6440`.

Tag `6440=0001` marks the start or the end of an overlay: a manual set, a
cancel, a return to schedule. A write that updates a running overlay omits it.
These writes omit it: a timer arm, the hot water timer, the `62e0` write of an
open window, and the write of a home or away switch to a zone that runs an
overlay.

One rule fits all 16 distinct `z/s?id=N` writes of the away capture (7 to away,
1 away temperature change, 1 open window, 7 to home). The rule applies to a
switch write or an away temperature write to a room zone with no overlay.
`6440=0001` appears when the write changes the effective target of the zone: its
power (`61e0`) or its temperature (`6200`). 11 writes change the target and carry
it. 5 writes keep the target and carry none: the 18 C zone in both directions,
hot water under a manual overlay in both directions, and the open window write of
a zone at 12 C. This rule is inferred from that capture. It is not read from
firmware. The target before the switch to away is observed on one zone only
(20.00 C at home). The other zones take the program setpoint of the return write
5 minutes later.

freedo writes these shapes. The away temperature is an install row of the zone
(`away_temperature_c`). freedo sends it on the valve scale, like every setpoint.
A switch or an away temperature change goes out through `EnqueueZoneSwitch`. This
function adds `6440` to a room zone with no overlay when the new `61e0` and
`6200` differ from the held ones, compared on the wire. The held target is the
head of the newest write queued to the writer, else the head in the zone cache.
An unknown held target counts as a change. A schedule block change goes out
through `EnqueueZoneRewrite` and carries none. A capture of 2026-12-03 holds a
block boundary on the commercial bridge: the cloud wrote `6160=1 6180=0 6020=1
61e0=1 6200=<new program> 6240=0 62e0=0` with no `6440`, 10 s before the time of
the block. An edit of the program that changes the block in force is different
there: the cloud wrote the same block with `6440=0001`, 0.3 s after the API call.
freedo sends that change with no `6440` (`tickHomeState`, preset change). Reads
of `z/s` restate the same head. Preheat before arrival has
no tag on this plane.

A timer is `6240=3` (`until_next`) with the setpoint of the overlay. No duration
travels on the air and no `z/activity` exchange appears. The coordinator keeps
the deadline and writes `6240=0` when it expires. A 30 min timer on a room and a
4 h timer on hot water carry the same body.

The `6240` values come from the overlay capture. The app API set five overlays
on zone 10 in a row. Each bridge write on `z/s?id=10` carried `61e0=1`, `6200`
(the program setpoint), `6260=1`, `6280` (the overlay setpoint) and `6440=1`. The
delete carried neither `6260` nor `6280`:

| 6240 | app termination |
|---|---|
| 0 | overlay deleted, back to auto |
| 1 | `TADO_MODE`, until the next automatic change |
| 2 | `MANUAL` |
| 3 | `TIMER` (600 s) and `NEXT_TIME_BLOCK` |

The app API answered a `TADO_MODE` overlay with `termination.type = TADO_MODE`
and a `projectedExpiry` equal to the next schedule block change of the zone. It
answered `NEXT_TIME_BLOCK` with `type = TIMER`. These answers are not in the
radio log. From them, `TADO_MODE` ends at the next block change or at the next
switch between home and away, whichever comes first. A timer and a next block
share 3, because no deadline goes on the air. freedo writes the rule
`until_auto_change` as `6240=1`. It arms a timer for the next block (none
without a program). It ends the overlay at the switch between home and away with
the write of an elapsed timer. That capture holds no end of a `TADO_MODE`
overlay. A capture of 2026-12-03 holds one, at a switch to away: the cloud wrote the away block
(`6160=2 61e0=0 6240=0 62e0=0`) with no `6440` to the zone of the overlay, and the same block
with `6440=0001` to the zones with no overlay. So the end write has the shape of an elapsed
timer, with the block of the new mode. Both captures are room zones: hot water takes `6240=1`
by analogy.

A manual change on a valve (the wheel) is a device overlay. The valve sends
`CON PUT h/<home>/z/N/overlay` with `6280` (the new setpoint), `6240=2` and
`6260=1`, and no `6200`. The coordinator answers `2.05` with no body. About 3 s
later, the valve sends `z/s?lid=N` with the overlay block: `6280` is the overlay
setpoint and `6200` is the scheduled setpoint. The coordinator relays it to the
other members. The body does not change with the end rule. The end rule is a
room setting of the cloud (manual, next block, timer from the PUT time). At
expiry, 1 s after the cloud deadline, the coordinator writes `z/s?id=N` to the
zone writer with `6240=0`, the program `6200`, `61e0 6160 6180 62e0` and no
`6440`. The device answers `2.04` and echoes `z/s?lid=N`. A cancel from the app
writes the same block with `6440=0001`.

freedo keeps the rule per heating zone (`device_overlay_end`, default
`until_next`) and the deadline in the overlay timers. No capture holds the wall
thermostat buttons or the commercial default rule of a new room. A zone write
that is queued before a device overlay and not yet on the air restates the older
block and would undo the overlay. It gives way to one rewrite of the overlay per
node, with the head and the `62e0` of now. A queued write with `6440` or a zone
configuration tag stays (`restateDeviceOverlay`,
`TestDeviceOverlayRestatesQueuedZoneWrites`).

The other members take a device overlay through the zone relays, minutes later
on the plant of #38. Until then they report the block the overlay replaced, or
the program. Such a report does not end the overlay: only the reporter's DELETE
and a coordinator write do. freedo keeps the overlay in the zone block, takes
the other tags of the report (`62e0`, `6200`), and answers a zone state read
with the overlay. Without that, the reporter read `6240=0` and no `6280` at its
next `GET z/N/s`, went to auto and kept the old `6280`. A member report of a
different overlay is a new change, and the zone takes it
(`behindDeviceOverlay`, `TestDeviceOverlaySurvivesAnotherMembersReport`,
`TestDeviceOverlayHoldsAgainstABehindMember`). The rule is in memory only: after
a restart, a report of the program ends the overlay again.

The elected reporter sends `DELETE h/<home>/z/N/overlay` with no body when the `6240` of the zone
goes to 0 on the device. The builder picks DELETE on `6240=0` and PUT with the block otherwise
(valve 0x11d1c, thermostat 0x11a94). The response handler (valve 0x117d0) clears the flag on any
code. A capture of 2026-12-03 holds one DELETE on the commercial bridge: a valve whose `6240` went
to 0 through a push of the old zone owner sent it, and got `4.04` 1.8 s later. The cloud held no
overlay of that zone then. freedo answers `2.05`, writes `6240=0` into the zone block and the
reporter's block, drops the overlay timers of the zone, and restates the queued zone writes in
overlay auto (`endDeviceOverlay`, `TestDeviceOverlayEndRestatesQueuedZoneWrites`,
`TestDeviceOverlayEndedOnDevice`).

A room off overlay carries `6260=0` and no `6280`. The capture of the app action
"off until the next time block" holds
`6160=1 6180=0 6020=1 61e0=1 6200=07d0 6240=3 6260=0 62e0=0 6440=0001`. The valve
answers `2.04` and republishes `z/s?lid=N` with `6260=0`. freedo writes the same
shape with `6240=2` for a manual off. A capture of 2026-12-03 holds that variant
from the cloud: `6160=1 6180=0 6020=1 61e0=1 6200=<program> 6240=2 6260=0 62e0=0
6440=0001`. Zone
rewrites and `62e0` writes restate `6260=0` from the zone cache.

A rewrite behind a write that the node has not taken yet restates that write.
Behind a queued return to schedule, the rewrite carries `6240=0` and no `6260`,
even while the cache still holds the off overlay (`restatePending`,
`TestRewriteBehindReturnFromOffReachesZone`).

On a zone that the window engine does not drive, every write keeps the `62e0` of
the newest write queued ahead of it, an open-window write included. Without a
queued write, it keeps the value that the node holds. A driven zone takes the
value of the engine (`zoneOpenWindow`, `TestZoneWritesKeepOpenWindow`).

The daemon restates a zone, after a change of its correction, from the block a
queued write sets before the one the zone holds. A new overlay behind a queued
return to schedule carries `6440` (`PendingZoneBlock`,
`TestRestateKeepsQueuedReturn`, `TestSetpointBehindReturnStartsOverlay`).

Hot water is zone 0. The coordinator writes it to the wall thermostat with the
same block: `6020=2`, `6200=5500`, overlays 0, 2 and 3, and `6260=1` with `6280`
when an overlay is set.

Hot water follows home and away like a room zone. In away, a hot-water zone with
no overlay reads and takes `6160=2 61e0=0 6240=0`. The thermostat takes the DHW
enable from `61e0` and turns hot water off.

A manual overlay keeps `6240=2 6260=1 6280` under the away head. The cloud away
read of zone 0 shows this (`6160=2 61e0=0 6240=2 6260=1 6280=48.00`, heat-demand
capture). The enable comes from `6260`, so hot water stays on. The cloud write of
the same state in the away capture reads
`6160=2 61e0=1 6200=38.00 6240=2 6260=1 6280=48.00` with no `6440`.

A hot-water zone without an away program takes `61e0=0` and no `6200` from
freedo in away. The away burst restates the overlay. A block change of its home
program waits for the return home. The return home writes the block in force with
the overlay (`TestHotWaterFollowsAway`, `TestHotWaterOverlayHoldsThroughAway`).

A hot-water zone with an away program takes the block of that program in away:
`6160=2 61e0=1` and the block setpoint in `6200`, with no overlay, and `61e0=0`
with no `6200` for an off block. Each block change of the away program writes the
zone (`TestAwayProgramHotWater`). No capture shows this shape: the cloud writes
`61e0=1` with `6200` on hot water in away only under a manual overlay, as above.
It is not verified that the thermostat keeps hot water on at the `6200` of a write
with `61e0=1` and no overlay.

The thermostat reports the hot water setpoint as tag `045b` on `h/<home>/hvac/mon/dhw`, in
centi-degrees. The capture of the 53.00 C write shows `14b4` 19 s later. freedo shows the
value as `DHWSetpointC` of `GET /api/boiler` and never writes it.

A valve that is resyncing its configuration answers `5.03` to a `z/s` write, and
the coordinator retries. `5.03` is a device-busy answer. The answer closes the
CoAP exchange. So freedo retries every write after a 5.xx under a new MID and
token. A resend under the same MID could read the answer back from the
deduplication state of the device (`remintDownlink`,
`TestServerErrorRetryMintsNewIDs`). The retry never goes out in the rendezvous
that carried the 5.xx. It waits for the retry deadline of the daemon on an
explicit dispatch, else 2 s (the CoAP `ACK_TIMEOUT`). Each 5.xx costs one try
(`TestServerErrorWaitsForTheRetry`).

Every coordinator `z/s?id=N` write restates the whole block. A newer write to the same zone on the
same device replaces a queued write that is not on the air. So a device that is off the air takes
the newest state only. A queued write with `6440` or a zone configuration tag (`6060`, `6340`,
`6400`) stays when the newer write lacks it, because those tags mark an event
(`supersedeZoneWrites`, `TestSilentDeviceKeepsOneZoneWrite`). The same holds for `d/config`: the
newest document replaces the queued ones, because each write homes the motor of the valve. A capture
of 2026-12-03 shows the stroke on the commercial bridge: 11 s after a `PUT d/config` a valve
reported `0265`=0 and `0294`=0, 24 s later 1880 and 1899, and 11 s after that 192 and 211, its
values of before. Child lock, calibration, `d/dbg2/tlvs` and firmware writes all go out in order.

The byte-exact fixtures hold the away shape of a zone at the default alone:
`6160=02`, `61e0=00`, no `6200`, and a return-to-schedule downlink (`6240=0`)
that omits both `6260` and `6280`. `BuildSetpointCoAP` and `tado/command.go`
reproduce those two bodies byte for byte (`TestBuildSetpointCoAPMatchesCaptureBlock`
in `tado/build_coap_test.go`). A delivered write stores in the zone cache the
head that it carried, home or away, with `6200` after `61e0`
(`TestZoneReadsRestateTheHomeState`).

freedo builds both states and keeps the timers. `SetHomeState` gives the
emulator the home flag and the `6200` of each zone. The daemon evaluates the
weekly programs on its own clock and pushes `6200` at every block change. A write
with a duration arms the coordinator-side deadline that queues the return to
schedule.

The deadline belongs to one zone on one node (`<wire EUI>|<zone>` in the stored
state). The wall thermostat holds the hot-water deadline and the room deadline
apart. A write that ends one overlay leaves the other deadline in place
(`TestOverlayTimersPerZone`). A stored deadline keyed by the node alone restores
on the zone that it names. A deadline ends when the node takes the write that
ends its overlay: the return to schedule, a mode, or an overlay with no duration.
Until then the node still runs the overlay. So a tick that finds a write to the
zone queued adds none. A return that the retry limit or a 4.xx other than 4.00 and
4.02 drops leaves the deadline due for the next tick (`TestDroppedReturnKeepsTimer`,
`TestModeEndsTimer`). A reload that removes a zone drops its deadlines.

A node that answers a write that arms or ends a deadline `4.00` or `4.02` takes no
resend: `PUT z/s` answers `4.02` for a bad query or a zone id missing from the zone table
of the node (see "Zone with no device that has role bit 3"), and it never answers `4.00`.
freedo closes that deadline, also in the stored state. The deadline is the one the
refused write armed (a boost, a timed setpoint, a hot-water overlay) or ends (the return
of an elapsed timer, a mode, a return to schedule). The zone cache takes a block only when
the node takes the write, so the zone stays as the node holds it. freedo logs one warning
with the node, the zone, the code and the kind of the write. It says "zone id unknown to
the device (stale zone table)" for `4.02` and "bad request" for `4.00`. It also queues the
`d/config` re-read trigger for the node, at most once per hour for a node, also when
another path queued a trigger. Any other failure keeps the retry above
(`TestTimerReturnRefusedClosesTheTimer`, `TestTimerStartRefusedClosesTheTimer`,
`TestTimerRefusedRereadsOncePerHour`).

The node cache holds one heating block per node and records the zone that it came
from. A write to another zone of the same node restates the zone cache instead.
The wall thermostat reports only `z/s?lid=1` in every capture, so the guard
changes nothing on the captured traffic (`TestThermostatBlockKeepsItsZone`).

Only the 1 s tick writes a block change. A command before the tick leaves the
change owed to every other zone. The block that each zone took is stored in meta
`program_blocks`. The first tick after a restart writes once each zone whose
program moved while the daemon was down
(`TestHandlerInBoundaryGapKeepsBlockChange`,
`TestRestartAcrossBoundaryRewritesDueZones`).

The baseline moves when a rewrite is queued, and the queue is not durable. So
every zone rewrite (`rewriteZones`, `releaseShifts`) also records its member
in meta `program_owed`. The emulator numbers each zone block write that it queues
(`ZoneWriteMark`). A 2.xx to that write, or to a newer zone block write to the
same member and zone, settles it (`ZoneWriteDelivered`). The first tick after a
restart queues each owed write again, once, with the state then in force. A
restart with nothing owed writes nothing (`TestRestartBeforeDeliveryKeepsBlockChange`,
`TestRestartBeforeDeliveryKeepsAwaySwitch`). A running early start is stored in
meta `early_starts`, so a restart before the boundary keeps the early block
(`TestRestartDuringEarlyStartKeepsBlock`). The three keys are saved in one
transaction.

Every write takes `6200` from the program that the daemon pushed for the zone,
else from the zone cache, never from the node, because the wall thermostat sits in
two zones. With neither, a home write leaves `6200` out and the device keeps its
own (`homeBlock` in `tado/emu.go`). A zone with no program has no block change: freedo
writes it at a switch between home and away and at a command, never at a block change or at
the start (`TestZoneWithoutProgramWrites`). A delivered write records in the node and in
the zone cache the `6200` that it carried. A write without `6200` leaves both as
they were (`sentSchedC`, `keepZoneSchedC`). An open-window write to a node with no
known block waits for a `6200`.

### Session id

CoAP option 2048 carries a session id of 8 bytes. The `025e` TLV of the
`auth/token` or `auth/key` 2.05 answer assigns it. A device stamps the value that
it received on every message that it authors, until the next session
initialisation. The `auth/token` answer carries no option at all.

The coordinator forwards a zone-plane message byte for byte and never adds option
2048. In the app capture and two long watch captures, all 1444 relayed pairs (623
requests, 821 answers) are identical on both hops. A relayed request carries
option 2048 only when its author stamped it (75 of 623). No relayed request gains
it. The same holds for a relayed empty ACK or RST: RFC 7252 allows no option in an
empty message, and the bridge relays it as the same 4 bytes. freedo forwards
`CoAPMessage.Raw` unchanged (`buildZoneHop`).

A request that the coordinator itself authors carries no option 2048 either: every
`z/s?id=N` downlink in `tado/testdata/frames_69ec.txt` holds options 7 and 12
alone. The one captured `d/pair` is the exception. It holds a single-use value
that matches no session id.

Option 2048 is above every standard option, so it always encodes last, right
before the payload marker.

The cloud serves a new `025e` on each `auth/token` exchange. In the pairing
capture, one valve gets four different ids in four exchanges. Each retransmission
of one exchange gets the id of that exchange. freedo derives the id from the wire
EUI of the device, so a device always gets the same id.

freedo stores the session id that it served, and when, in `meta.sessions`. After a
restart, a device whose requests echo that id reads as adopted, without a new
`auth/token`.

### Weekly schedule

The document is nanopb: a `Schedule` of `DayProgram` of `Entry`. A program
carries the day mask on field 1 and its entries on field 2. An entry carries the
minute of day on field 1, the setpoint in centi-degrees as a signed varint on
field 2, and the enabled flag on field 3. The device copies field 3 verbatim to
zone tag `61e0` (power on). A value of 0 selects the 5 C fallback. The API
`enabled` value is field 3. `EncodeSchedulePrograms` writes the document and
`DecodeSchedule` reads it back. freedo serves the document on
`h/<home>/z/N/sched` and `d/<serial>/sched`, with Block2 of 128 bytes and an
ETag derived from the document.

`EmuState.SetSchedule` takes one or more day programs. These rules apply:

- Every mask selects at least one day.
- Two masks share no day.
- The masks together cover the seven days.
- Every program starts at minute 0, and its minutes increase strictly up to 1439.
- Each program encodes to at most 255 bytes.
- The whole body stays within 0x719 bytes.

The device re-encodes each day program into one config slot per day
(`0x29a`+day, `sched_program_write`) and rejects a blob over 255 bytes. The
check counts the day mask field, which the device may not keep in the slot.
`PUT /api/zones/N/schedule` validates the programs and writes the same document
to every zone member.

A device fetches the weekly program only when its `d/config` tag `02b3` is 1. It
then GETs `h/<home>/z/N/sched` (Block2 128, ETag) at boot, 24 h after a 2.05 or
2.03, and 10 min after an error. Each 2.05 of `z/N/config` (event `0x16d`) also
zeroes the held ETag and arms a full fetch. The request build (valve `0x2a1f0`)
runs only while the byte at `0x200082f8`+`0x38` is 1. The init at `0x2a52c`
loads it from cfg `0x2b3`.

The device serves `d/sched` with POST only. Its dispatch node (init image at
valve `0x3ad8c`, thermostat `0x5caa4`) holds a POST handler and no other, so GET,
PUT and DELETE get 4.05 (`coap_resource_dispatch`, valve `0x2a8a4`). The POST
handler (valve `0x2a1e8`, thermostat `0x291f0`) ignores the payload and runs the
fetch timer callback (`sched_fetch_timer_cb`, valve `0x2a1c4`, thermostat
`0x291cc`). The callback arms the fetch, resets the Block2 state and keeps the
held ETag. The handler sets no response code, so the answer is the server default
2.05.

`EmuState.SetSchedule` queues one empty `POST d/sched` (`BuildSchedFetchCoAP`)
when the served ETag moves and the resolved `02b3` of the device is 1. A trigger
that waits in the queue covers later documents. A trigger on the air does not.
The 2.05 of the device closes it (`TestScheduleEditQueuesOfflineFetch`,
`TestAPIScheduleEditQueuesFetchTrigger`). No capture shows the POST on the air.

The response handler (valve `0x2a344`, thermostat `0x2934c`) parses every 2.xx
except 2.03 as the document. A body that does not cover all seven days, an empty
body included, writes cfg `0x2b4` = 0, and the stored program stops. A 4.xx or
5.xx keeps the program. A device that freedo holds no document for gets 2.03 with
the presented ETag. After 25 min without coordinator answers, the device applies
the program to its heating zone (`6020` = 1). With `02b3` = 0 it never fetches.

The commercial coordinator keeps `02b3` at 0, so the captures hold no `sched`
exchange. The program reaches a zone as `6200` in the `z/s` writes, which the
coordinator pushes at every block change. freedo does the same and also serves the
program for the offline case. Bit 0 of the day mask is Monday and bit 6 is Sunday:
the valve evaluates the mask with (tm_wday+6)%7
(`sched_eval_setpoint_and_next`@0x216c0). The served shape and the acceptance of
several day programs stay unverified on the air.

### d/config write

Every accepted `d/config` write is a CoAP CON 0.03 to the bare path
`d/config`, with Uri-Port `ffff`, Content-Format 42 and no query. The device
reads the same document back from `d/<serial>/config`.

The write carries the whole document, never the changed tags alone, in this
order:

`0143 0140 015d 015c 02b3 021a 0149 015e.. 0158 015a`

Tag `015a` closes the document. Tag `021a` is the constant `0000`. Tags `013f`
and `02b2` appear in no capture. freedo emits `013f` only when a caller sets it,
and `02b2` in every document of an installation. Both go between `02b3` and
`021a`. A field that the coordinator never saw goes out with the captured
default: `0143`=0, `0149`=0, `0158`=`0200`. Bit 9 of `0158` is the "dazzle mode"
of the tado app: the cloud writes `0200` with the mode on and `0000` with it off
(capture of 2026-12-03).

The document of the wall thermostat is shorter:
`0143 0140 015d 015c 02b3 015e.. 0158`, with no `021a`, no `0149` and
`0158`=`0000` (app capture and long watch capture). freedo serves that shape to
the thermostat (`thermostatConfigDocDefaults`), unless an operator turns on its
change notification, which sets bit 9 and requests a re-read. That needs a room
record and the held interface module id in the document, or no id after a clear.
One RU02 without a boiler read the document with bit 9 set (`2.05`), held it at
its next GET (`2.03`) and showed the animation on a remote change (log of
2026-12-29). The behavior with a boiler is untested. A stored thermostat document
in the valve shape changes its ETag once at the next start, and the thermostat
reads it again. The thermostat has no motor, so the read homes nothing.

Tag `015d` is the id of the interface module of the device. It has no default.
Every valve document carries 112 (0 reads as 112). Any other value leaves the
valve without its controller after the next restart, and `7fff` tears it down.
The id 112 matches no thermostat image and stops the boiler interface.

On the wall thermostat the id selects the STM32 firmware image. The only source
is the nRF52 record `015d` (flash pages 0xf2 and 0xf3). Three writers exist: the
tag callback of the `d/config` document (0x1e33e), the factory reset (0x313fc,
value 0) and the default builder (0xad28, value 0 when the record is absent). The
thermostat does not detect the module. The registry of ids is the nRF52 table at
0x59fb4. Each image is the base image plus one overlay for the id, and the
`hvac/codes` report echoes the record: it holds no fact of its own.

- A `d/config` 2.05 with Block2 number 0 first writes attribute `016c` (0x1e532).
  That write erases the config store (pages 0xf2 to 0xfb) and loads the factory
  defaults. The callback then stores only the tags of the body. A body without
  `015d` therefore deletes the id. A 2.03 changes nothing (0x1e4f0). The wipe also
  deletes the ETags of `c/N/config`, so that GET is unconditional after each
  `d/config` 2.05.
- The id takes effect at event `016d`, which the thermostat raises when a
  `c/N/config` 2.05 completes (0x1cf50). The supervisor (0x1b7d4) then stops the
  STM32 link and starts the flasher (0x30cd4). The flasher puts the STM32 in its ROM
  bootloader, reads 512 pages of 128 bytes and rewrites each page that differs
  from the image of the id. Both interface managers restart with the id. No reboot
  is needed. The nRF52 boot applies the id too (0x1b8b4).
- A wrong id costs the STM32 application until a valid id is served. An id in no
  table makes the flasher erase and write pages from a buffer it did not fill. The
  ROM bootloader stays, so a valid id repairs it. An id that the flashed overlay
  does not know starts no module. No code changes `015d` after a bus error.
- An absent record makes the flasher use 200 (0x30ac0). The nRF52 manager reads
  `7fff` (0xfb82) and starts no module (0xfd70), so nothing drives the relay
  again and it keeps its last state. The STM32 link starts: 0x1b77c answers 1 for
  `7fff`. The `hvac/codes` report leaves the tag out. A stored 0 is the hardware
  default on the nRF52 (0xfd50, 0x12ee4: 200 for hardware type 0x0d, else 1) and
  200 on the STM32. The hardware type is attribute `000a`, byte 0x6a of the
  factory page at 0x7f000. The analysed thermostat holds type 2. Type 0x0d skips
  the flasher and the STM32 link at boot.
- After the wipe of a `d/config` 2.05, the default builder runs only when the body
  has no `015c` or every `015e` zone id is 0 (0x1e5be to 0x1e61a). The boot path
  (0xea64) runs it only when `015c` is absent. A body with `015c` and one `015e`
  record of a nonzero zone therefore leaves `015d` absent.
- The commercial bridge has no code that reads or writes `015d`. The cloud builds
  the document: every captured thermostat document carries 71.

The ids and what they select:

| Ids | Family | What starts |
|---|---|---|
| 71 | `opentherm` | OpenTherm driver |
| 80, 83 | `ebus_a` | eBUS A driver (variant 1 for 80, 2 for 83), own eBUS address 0x10 for 80 |
| 121 | `ebus_b` | eBUS B driver |
| 4, 122 | `ebus_c` | two eBUS C drivers |
| 20, 22, 23, 24, 50 | `km` | KM-Bus and Bosch drivers |
| 41, 43, 44 | `ht_bus` | HT-Bus driver |
| 120 | `ems` | UBA (EMS) driver |
| 100, 110, 111, 123 | `bsb` | BSB drivers |
| 31, 32 | `scom` | SCOM drivers |
| 3, 10, 11, 12, 30, 40, 42, 60, 61 | `analog` | Vaillant analog PWM drivers |
| 1, 5, 6, 7, 9 | `relay` | the nRF52 relay module (0x5bd78), no STM32 bus driver. The relay switches at each change of the heat demand across 5 % (0xa944: on 0xa6b0, off 0xa8b4) |
| 0, 200 | `none` | no STM32 bus driver: the eBUS A image with null functions. 0 is the hardware default (see above). 200 (record 0x5bd9c) drives the relay into its heat demand state five times when the module starts (0xab48, 0xab0c), and never again. freedo refuses 0 and 200 in the PUT |
| 202 | `stub` | two functions that return 1, no bus |

freedo holds the same table in `tado/interface_module.go`. It refuses 0, 112,
`7fff` and every id outside the table. It stores the id (table
`interface_module`) and learns it from the `hvac/codes` report only while it holds
none. It also learns it from a `d/config` document held for the thermostat. The
stub id is learned with a warning in `/api/health` `interfaceModuleIssues`. A
refused id in the stored state is dropped at restore, logged as
`interface-module-dropped` and listed there as refused. The boot goes on.

A report of an id other than the held one means that the thermostat has not
applied the document yet, or that another coordinator wrote the id. freedo keeps
its id, logs `interface-module-warning`, lists it in `interfaceModuleIssues` and
queues the re-read trigger again, at most once in 10 minutes for each thermostat: a
thermostat whose store already matches the served ETag answers each trigger with 2.03.
An operator sets or changes the id with
`PUT /api/install/devices/{ref}/interface_module` (see
[API.md](API.md#interface-module-id)): that call is the only way to change a held
id. The new document carries the id under a new ETag, with the re-read trigger.
The thermostat reads it, raises `016d` and reflashes. It needs no reboot.
`TestThermostatKeepsItsModuleAgainstAReport` covers the report.

On a plant with `no_boiler` on, the same `PUT` with `"module": null` clears the id. freedo
then serves a document without `015d` under a new ETag, with the re-read trigger. The 2.05
wipes the store, so the thermostat holds no id: it starts no module, and its relay is not
driven again. A thermostat on a plant without a boiler ran in this state on air. freedo
refuses the clear for a thermostat in no zone: its document has no `015e` record of a nonzero
zone, so the default builder would write 0 back, and 0 is the relay on hardware type 2. While
the id is cleared, freedo learns no reported id: it logs `interface-module-warning` and queues
the re-read trigger, at most once in 10 minutes. The database stores a cleared id as 0, which
is never a held id. The id 200 does not replace the clear: it leaves the relay in its heat
demand state. `TestClearedModuleServesTheDocumentWithout015d` covers the document.

The thermostat gates every uplink after `d/config` on a `2.05` or `2.03` of it.
The report pump (0xe6dc) skips the rest of the cycle while 0x1e6dc reports the
gate closed. The response handler (0x1e4b4) opens the gate only on `2.03` or a
complete `2.05`. A 4.xx or 5.xx leaves it closed. The requests before the gate are
`device_auth_post`, `factory_reset_put`, `fw_state_put` and `time_get`. None of
them carries `015d`, so an error answer would keep `hvac/codes` from ever
reporting the id.

Until freedo knows the id, it holds no document for the thermostat, and
`/api/health` names it in `interfaceModuleUnknown`. The answer to its `d/config`
GET depends on the ETag, because of the wipe above:

- A GET with an ETag gets `2.03` with the same ETag and no body. The store and
  the id stay, and the gate opens. A later block of a transfer is not answered
  this way.
- A GET with no ETag gets `2.05` with the installation document without `015d`
  (`withheldModuleDocument`), which freedo does not hold. The thermostat has no
  store worth keeping then, and the answer opens the gate.

`TestThermostatWithoutModuleKeepsItsStoreOnAnETagGET` and
`TestThermostatWithoutModuleServedWithout015d` cover both. No capture holds a
thermostat `d/config` GET with an ETag, so both tests use synthetic frames.

Tag `02b3` is the offline schedule enable. freedo sets it in every document that
it serves or writes. The value is the one that a per-device write through
`POST /api/nodes/{id}/config` (`offlineScheduleEnabled`) set, else the
`options.offline_schedule` of the installation, 1 by default. The per-device value
stays until the device leaves the installation.

Tag `02b2` is the UTC offset in signed minutes. freedo derives it from
`options.utc_offset_min` when set, else from `options.timezone` (IANA name,
default the zone of the host) at the current instant. Valve and thermostat
firmware apply it at runtime: the per-record callback of the `d/config` response
(valve `0x1fb30`, thermostat `0x1e474`) stores it, calls `rt_time_epoch_set`
(offset x 60000 ms) and kicks the schedule engine (`sched_engine_kick`). The boot
path (`app_net_provision_init`) reads the stored value too. One write is enough,
with no reboot.

At a DST transition or an option change, the daemon serves the new offset to the
thermostat at once (new ETag, re-read trigger). It writes the new offset to one
valve every `options.utc_push_spacing_sec` (default 60), because each write homes
the motor. The document and `utc_settled` move at enqueue and persist. A push
while an operator `d/config` write is still queued replaces that write with one
document that carries both (`TestConfigWritesCoalesce`). The write that replaces a
queued one counts as queued for a clear of `02b3` and for a reload
(`TestConfigWriteReportsCoalescedWrite`). The valve also re-reads `d/config`
hourly with a conditional GET (`config_sync_due_check`@0x1fd98, ETag from
`config_request_build`@0x1fd08).

The daemon evaluates the weekly programs, the early start and `until_next` on the
same clock that the devices run (`programLocation`): a fixed zone of
`options.utc_offset_min` when set, else the zone of `options.timezone`, else the
zone of the host. An entry minute is a wall-clock time, so on a DST day a 07:00
entry starts at 07:00 local (`time.Date`), not seven hours after midnight.

Tag `0140` has no default: a write of 0 would clear an offset that the operator
set on the device. The signed centi-degree value of -70 is `ffba`.

A `PUT d/dbg2/tlvs` record reaches the served document, under the ETag that the
valve holds, only on the 2.04 of the valve. A 4.xx answer, or a write that the
retry limit drops, leaves the document as it was. If the daemon patched the
document earlier, the conditional GET would earn 2.03 and the valve would never
get the value (`TestDbg2PatchesTheDocumentOnDelivery`). A `d/config` write queued
behind it carries the record too.

For a valve with one `015e` record and an 8-byte `015a`, the document is 55 bytes
and the app plaintext is 99 bytes, with the captured 6-byte CoAP token.
`TestConfigDocumentMatchesCapture` pins both documents byte for byte.

The wall thermostat takes its configuration on the read path only. Its
`PUT d/config` handler (thermostat 0x1e230) ignores the payload. The handler
writes ff..ff to `015a` and flags `config_request_build`@0x1e64c to GET `d/config`
at once, instead of on the hourly timer. The handler answers 2.04 and does not echo
Block1, so `coap_server_request_process`@0x21150 turns the last block of a Block1
upload into `5.01`. The 64-byte Block1 PUT of the commercial coordinator gets 2.31
then `5.01`, and the thermostat GETs `d/config` about 9 s later (pairing capture).
An empty PUT without Block1 gets 2.04, and the thermostat GETs `d/config` within
about 2 s (observed on air).

Every change that moves the ETag of the served document of the thermostat queues
one empty `PUT d/config` without Block1 as the re-read trigger
(`setConfigDocument`, the one writer of `cfgDoc`). These changes do it: a `0140`
write, a flow limit (the ETag hashes the served `2040` values), an installation
reload (`015e`, election, zones, `02b3`, `02b2`), a DST transition, a cleared
per-device `02b3`, a restore and a learned `015d`. A restore queues the trigger
when the rebuilt document has another ETag than the one held before. A restore
that changes the interface module id queues it in any case and logs a warning with
both ids (`TestRestoreThatChangesTheModuleWarnsAndQueuesTheReread`): the restored
document can carry the ETag of the restored backup. A change that keeps the ETag
queues nothing. A trigger that waits in the queue, not on the air yet, covers
later changes (`TestThermostatRereadOnEveryETagChange`). The GET after it earns a
2.05, and after a 2.05 the thermostat GETs `c/<N>/config`.

`EnqueueConfig` to the thermostat queues no document write (`serveConfig`). A
write that moves only `0140` goes into the served document under a new ETag and is
stored with the desired state. `config_report_response_handle`@0x1e4b4 parses the
body through the per-tag callback at 0x1e2e8. The callback hands `0140` to
`cfg_set_and_report` (0x1e346), then stores the ETag of the option in `015a`
(`TestThermostatCalibOffsetServed`). An explicit thermostat `0158` write is also
accepted under the conditions of "d/config write". A write that
moves any other tag stays refused. The callback takes `02b2`, `02b3` and the rest too, but the installation
owns them. The thermostat registers `d/dbg2/tlvs` too, and its image holds the store and the
`0140` handler of the valve (see "Debug resources"). No capture shows it apply a record there, so
mode `dbg2` stays refused on the thermostat.

The commercial system changes the offset with the `d/config` document on both kinds of device
(capture of 2026-12-03, a change of the offset in the tado API). The valve got `PUT d/config` with
the new `0140` 1.5 s after the API call, answered `2.04`, read both documents again and homed. The
wall thermostat answered `2.31` and `5.01` to the Block1 `PUT d/config`, read
`d/<serial>/config` 5 s later (`0140` = -160 in place of -210), and its next `z/p` push, 15 s
after the API call, read 19.49 C in place of 18.97 C. So the thermostat applies a served `0140`
at once. No capture holds a `d/dbg2/tlvs` or `d/dbg/st` request of the commercial system.

### d/lock and d/identify write

Both take the shape of the `d/config` write: a CoAP CON 0.03 to the bare path,
with Uri-Port `ffff`, Content-Format 42 and no query. `d/lock` carries `0290`:
`01` to lock and `00` to unlock. `d/identify` carries an empty payload. The VA02
answers `2.04` to both. A VA01 on firmware 54.20 answers `d/identify` with
`2.05 Content`, which freedo also accepts. The same VA01 applies `d/lock`, but no
CoAP answer to it was seen. The wall thermostat has no `d/lock` resource: its firmware
holds no `d/lock` path and it answers `4.04`. So `EnqueueChildLock` refuses it, and
the API answers 400 for any device that is not a valve. The thermostat has no child
lock in any form: its image holds no `0290`, its `d/config` record callback drops
unknown tags, and its `/lock` report suffix has no caller. It registers `d/identify`
the same way a valve does, and it takes the write: on 2026-10-12 a wall thermostat RU02
with firmware 215.2 showed "Hi!" on its display. The node view reads the
served lock state under `ChildLock`, null on a device that is not a valve.

A valve GETs `d/<serial>/lock` with Block2 0/0/128. The captured answer is a
`2.05` with ETag, Block2 0/0/128 and `0290`=`00`. Every valve with the lock off
reads the ETag `31cfbb11e5533758`. freedo serves the same options with the ETag
that `configEtag` derives from the body.

### Debug resources

The valve and the wall thermostat both register `d/dbg/m` (GET, POST), `d/dbg/st` (GET, PUT) and
`d/dbg2/tlvs` (PUT) as CoAP receivers. The addresses below come from a static reading of
`valve_nrf52_flash.bin`, and of `thermostat_nrf52_flash.bin` where the text names the thermostat.
The commercial coordinator sends none of these requests in any capture.

`d/dbg/m` registers GET handler `coap_res_memread_handler`@0x2020c and POST
handler `coap_res_stats_read_dispatch`@0x200a4. GET takes decimal `adr` and `len`
query values. A nonnegative address selects a direct `memcpy`. Bit 31 selects the
external SPI flash instead, at `adr & 0x7fffffff`. The length is truncated to 8
bits. A missing value, or one longer than 10 characters, gets 4.00. Text that is not a number
parses as 0 or as its leading digits. An external-flash error gets 5.00.
Success gets 2.05 with Content-Format 42. Below bit 31 no range check guards the
copy, so freedo reads only inside the internal flash 0-0x7ffff, FICR and UICR
0x10000000-0x10001fff and SRAM 0x20000000-0x2000ffff, or from the external flash
(`debugMemoryReadable`).

The response buffer holds 134 bytes. The CoAP engine hands every handler the buffer at offset
0x88 of a transaction record with the capacity 0x86 (0x2342c), and cuts the answer to 134 bytes
(0x247f6). The records are 4 elements of 272 bytes in a pool at 0x20007364. The GET handler copies
`len` bytes with no check (0x20280), so a length above 134 writes up to 121 bytes after the
buffer: into the next record, or into RAM from 0x200077a4 for the last record. freedo takes a
length of 134 at most (`debugMemoryReadMax`).

POST takes the decimal query `f` and dispatches to one of 12 readers at 0x38144.
The dispatcher tells each reader that the buffer holds 196 bytes (0x200de). It holds 134, and
the answer is cut to 134 bytes. A missing `f` gets 4.00, an unknown one gets
4.04, and a reader failure gets 5.00. Success gets 2.05 with Content-Format 42.

| `f` | Handler | Effect in the firmware |
|---|---|---|
| 1 | 0x201f6 | copy the request payload to the response; a payload above 134 bytes overruns the buffer |
| 2 | 0x14b54 | body `[start,count]`: read `count` consecutive CC110L registers |
| 3 | 0x14b98 | body `[start,count,data...]`: write consecutive CC110L registers |
| 4 | 0x14bdc | mask the GDO interrupts, reset the CC110L, reload its 47-byte configuration, enter RX and restore its channel |
| 5 | 0x2019e | return the unused stack as a big-endian u16: the bytes from 0x20009b90 up to the deepest stack use (fill 0xAAAA at boot, 0xeb10) |
| 6 | 0x2018c | return one byte: 64 minus the dispatch event-queue high-water mark |
| 7 | 0x20180 | set the MAC parameter at 0x20000370 to 0, reset the MAC state and restore 0x80 after 250 x 128 RTC ticks (0x15f6c, 0x15928) |
| 8 | 0x14c0c | body `[threshold -7..7, MAX_DVGA_GAIN 0..1, rounds]`: on each of 30 channels count the samples with carrier sense set, return 30 count bytes, then reload the CC110L configuration |
| 9 | 0x201b0 | reset the diagnostic counters, including the MAC state-time and device attributes |
| 10 | 0x201d8 | return 15 MAC state-time counters and two profiling counters as TLV |
| 11 | 0x201ba | return 26 device diagnostic attributes as TLV |
| 12 | 0x14cec | write AGCCTRL1 and AGCCTRL2 from a three-byte body, with no check that the radio is off; the next reload of the configuration restores them |

The resource is not read-only. Functions 3, 4, 7, 8, 9 and 12 change device state
or radio behaviour. freedo sends none of these functions.

Functions 10 and 11 are not free of side effects either. Each first clears 196 bytes from the
start of the 134-byte buffer (0x105a0), so each call sets to zero the 62 bytes after the buffer:
the head of the next transaction record, or RAM from 0x200077a4 for the last record. The pool
hands out the lowest free record and clears a record when it hands it out, so the write does no
harm while the next record is free. It can damage a transaction that is in flight in the next
record. The answers of 2026-11-07 showed no such damage.

Functions 10 and 11 first fold the elapsed RTC16 ticks of each active state into
15 u32 accumulators at 0x200092f8 (0x17c50). The answer is a TLV stream in the
`d/config` record form. Function 10 (body 0xb330) needs a buffer above 104 bytes.
It emits each nonzero accumulator as a 4-byte value under the tag of the same
index in the table at 0x37790: `0223`, `0229`, `0228`, `0232`, `0226`, `0227`,
`0245`, `0224`, `0225`, `0231`, `022a`, `022b`, `022c`, `0244`, `0243`. Then it
emits two u16 profiling values as 4-byte values, `0251` (0x17d90) and `0231`
(0x17de0). The store refuses a duplicate tag (`coap_tlv_store_insert`@0x104f4),
so when accumulator `0231` is nonzero the profiling `0231` is missing.

Function 11 (body 0xb3f0) needs a buffer above 133 bytes. It emits all 26
entries of the u32 array at 0x2000934c under the tags of the table at 0x3775c:
`022e`, `0230`, `022d`, `022f`, `0233`, `0234`, `0235`, `0236`, `0237`, `0238`,
`0239`, `023a`, `023b`, `0249`, `023c`, `023d`, `023e`, `0241`, `023f`, `024c`,
`024d`, `024e`, `024f`, `0250`, `0252`, `0253`. `024c` and `024d` carry 4 bytes,
the others the low 2 bytes. Function 9 resets these values.

A state-time tick is one count of RTC2 (`nrf_rtc_now16`@0x12448 reads COUNTER at
0x40024504) with prescaler 0 (u16 at 0x37b1e): 32768 Hz, about 30.5 us. Each
state sets its flag at 0x20009334 and a 16-bit start stamp at 0x200093b4 on
entry, and folds the elapsed ticks into its accumulator on exit. A state must
fold at least every 2 s, or the 16-bit stamp wraps. These meanings come from a
static reading of the code that sets each flag:

| Tag | State | Evidence |
|---|---|---|
| `0223` | CPU awake, ISRs and busy-waits included | initial state 0x124a2; leaves before `WFI`@0x2f90c |
| `0224` | sleep in `WFI` | 0x17c9c(0,7) before `WFI`, (7,0) after; wake ISRs leave it first |
| `0226` | CC110L transmitting | from `SIDLE` to MARCSTATE leaving 0x13 (0x14528, 0x1445c) |
| `0227` | CC110L receiving | from `SRX` or the end of a TX to `SIDLE`, `SPWD` or a TX (0x146ee, 0x13f08) |
| `0228` | external flash read | 0x248ee, opcode 0x03 |
| `0229` | external flash program and erase | 0x24a42, 0x24b76 |
| `0232` | inside `coap_report_enqueue` | 0xd8b4 |
| `0245` | frame encryption and decryption | 0xb8ae, 0xb9b4 |
| `022a` | SAADC measurement window | 0x12c0e to 0x12bcc |
| `022b` | power on P0.31 for a device on a second I2C bus | 0x28050, 0x2fd5c; the device is not identified |

No code sets the flags of `0225`, `0231`, `022c`, `0244` and `0243`, so their
accumulators stay 0 and function 10 does not emit them. The profiling `0231`
therefore always gets in. It counts the ticks in the GPIOTE handler of pins 6
and 7 (0x2f928, 0x17db8). The profiling `0251` counts the ticks in the handler
of one dispatch node (0x17d54). The setter of that node (0x17d9c) has no caller
found, so `0251` probably stays 0.

The function 11 values are counters, except `023d` and `023e`:

| Tag | Counts | Evidence |
|---|---|---|
| `0230` | CC110L frames read with the CRC bit set | 0x140a2 |
| `023b` | CC110L frames with the CRC bit clear | 0x140a2, 0x14260 |
| `0249` | RX frames that time out after the length byte | 0x13fe6 |
| `022f` | CC110L transmissions, after `SIDLE` | 0x14528 |
| `0233` | unicast transmissions without a valid MAC ACK | 0x16628 |
| `0234` | transmissions with a valid ACK, or that need none | 0x16304 |
| `0235` | MAC FCS or header errors (software check) | `mac_rx_header_parse`@0x171f8, 0x15dc0 |
| `0236` | duplicate frames dropped (same sequence number and source) | 0x15b88 |
| `0237` | frames handed to a type handler after the duplicate filter | 0x15b88 |
| `023c` | CCM* MIC failures on received frames | 0xba50 |
| `0238` | CSL wake-up frames seen | 0x15a8c |
| `0239` | CSL wake-up frames accepted (PAN, broadcast or own address) | 0x15a8c |
| `023a` | CSL sample ticks that found activity | 0x159ee |
| `0252` | activity timeouts with no valid frame | 0x15706 |
| `022e` | frames handed to the 6LoWPAN input | 0x19664 |
| `022d` | 6LoWPAN fragments sent | 0x18f62 |
| `024f` | long waits (64 to 1280 ticks) before a CSL payload | 0x15784 |
| `0250` | short busy-waits (32 to 64 ticks) before a CSL payload | 0x15784 |
| `024c` | timer service runs with the next timer 1 tick away | 0x12608 |
| `024d` | timer service runs that arm RTC1 and allow sleep | 0x12608 |
| `024e` | timer service runs with a timer overdue | 0x12608 |
| `0253` | phase adjustments of periodic timers | 0x18074 |
| `023d` | last value: RSSI in dBm of the last frame to this device | 0x15a8c |
| `023e` | last value: LQI (7 bits) of the last frame to this device | 0x15a8c |

No code writes `0241` and `023f`, so they stay 0. No capture covers functions 10
and 11, and no device answer confirms these meanings.

One valve answered both functions on air (freedo 0.12.0-beta.4, 2026-11-07), each in
one 2.05 message without Block2. Function 10 carried the 12 tags this section
predicts, in table order and then `0251` and `0231`, each in 4 bytes. Function 11
carried the 26 tags. Its 16-bit values had wrapped: `0239` (accepted) read above
`0238` (seen), and `022f` below `0233` plus `0234`. So a function 11 value counts
from an unknown start, and only the change between two readings is usable
(`DebugStatsDeltaBetween`).

Two readings of the same valve 1420 s apart agree with the meanings above. The
`0223` and `0224` deltas add up to 1420 s at 32768 Hz, so the tick rate holds
and the two states cover all the time. The `022f` delta equals the `0233` plus
`0234` deltas (47 = 7 + 40), the `022e` delta equals the `0237` delta (43), and
the `0239` delta stays below the `0238` delta (70 and 112).

freedo reads functions 10 and 11 from valves only (`EnqueueDebugStats`) and names
the tags as these tables do (`debugStatNames`). The thermostat holds the same 12 function
numbers (table 0x5a9f8), but its readers are not traced. A state-time accumulator wraps
after 2^32 ticks, about 36 h, so freedo computes the time shares only from two
readings less than 36 h apart (`DebugStatsShareBetween`). The CPU is either
awake or in `WFI`, so the `0223` and `0224` deltas together must match the time
between the readings. freedo refuses readings that do not, as after a restart.

`d/dbg2/tlvs` registers only PUT handler `coap_res_tlv_write_handler`@0x20118 (thermostat 0x1e86c).
The per-record callback at 0x20088 byteswaps the tag and values of 2 or 4 bytes, then calls
`cfg_store_set`. Other value lengths pass unchanged. An empty body gets 4.00, a TLV parse error gets
5.00, and every parsed body gets 2.04. The parser (0x105f4) calls back for each record as it goes:
the records before a parse error are already written, and a truncated last record is ignored under a
2.04.

The parser limits each value to 19 bytes. It does not limit the record count to 19. A zero-length
value does not reach the callback. The handler has no tag whitelist. The provisioning, NVM and
shadow-RAM backends decide whether to claim a tag (table 0x379f0, match functions 0xd5bc, 0xcb40 and
0xcf9c). Each backend that claims the tag stores it, and the status of the last one wins. A backend
error does not reach the CoAP response, so 2.04 does not prove that a write was applied.

The callback reaches `cfg_store_set` through `coap_report_enqueue`@0xd8b0 (0x20024, 0xdaee).
`cfg_store_set`@0xfda0 walks the backend table and returns 0 when no backend claims the tag.
`coap_report_enqueue` puts the record in the attribute report FIFO only when `cfg_store_set` returns
0, and only a record of at most 4 bytes or one of the tags `00e7`, `00e9`, `019f`, `0293` and `20a0`
to `20af`. So a tag that no backend claims is not stored, but its record still reaches the
subscribers of the FIFO. A FIFO record, and any report built from it, proves only that no backend
returned an error.

The NVM backend claims `0140`, `0149` and `0158` from its id table at 0x37800 (thermostat 0x5a0e8,
the same 40 ids). It writes the record with a read-back and 3 retries (0xcc0a). The valve applies
each of the three at once, with no restart and no `d/config` read, through a subscriber of the FIFO.
The one of `0140` (0x2d38c) stores a signed 16-bit value and posts the event that reports the
temperatures again. `0149` (0x25e70) and `0158` (0x2507c) reach the display code. `0140` is
big-endian on the wire and counts hundredths of a degree: the cloud sends -50 for -0.5 C (capture of
2026-12-03). No code clamps it, on this path or on the `d/config` path, and the sum with the
measured value wraps at 16 bits.

These three writes start no motor stroke, no restart and no `d/config` read, as far as a static
trace shows. Only three subscribers of the valve take the tags: the two handlers above and one that
takes every tag (0x28580). That one and the ten functions that it calls do nothing for the three
tags (emulation of the code). The call closures of the handlers hold neither the motor state machine
(0xa96c), nor the start of a motor move (0x13628), nor a reset (0x2db28, 0x340c0), nor the
`d/config` and `z/config` clients (0x1f974, 0x2cb48, 0x10d68). The motor moves on tag `028f` = 1
(calibration), on `01c6` and on `4080` (target). The trace does not cover a call through a pointer
that the firmware builds at run time: a debugger with a breakpoint on 0x13628 would close that. No
capture shows this write on air.

The thermostat image holds the same `0140` handler (0x2ba44). Its nRF52 reads the temperature from
an I2C sensor (task 0x2babc) and adds the stored value there, then reports the sum. It has a `0158`
subscriber (0x25eba) and no handler of `0149`. The subscribers that take every tag do nothing for
the three tags. So a `d/dbg2/tlvs` write of `0140` has the same effect on the thermostat as on the
valve. freedo still refuses it there: the thermostat has no motor, and it applies a served `0140` at
once (see "d/config write"). freedo takes the 2.04 as delivery of these three tags: a 2.04 without
the write needs an NVM write error, which no answer and no report shows.

`d/dbg/st` registers GET (valve 0x202ec, thermostat 0x1ea40) and PUT (0x203f0, 0x1eb44). Both take
the decimal queries `tag` and `len` and answer 4.00 when one is missing. GET reads the tag from the
store, or from a RAM copy of recent reports (43 tags in the valve, 52 in the thermostat), and
answers 2.05 with Content-Format 42. It answers 4.00 for a tag that no backend claims and that
the copy does not hold. PUT writes one record through the path of `d/dbg2/tlvs`. It takes the
length from the query, up to 255 bytes in place of the limit of 19, and reads that many bytes
from the start of the body with no check of the body length. It always answers 2.04. freedo
sends neither.

The two write resources reach every tag of a backend. The provisioning backend (write 0xd67e)
commits to flash the tags `0001` to `0004`, `0006` to `0008`, `000a`, `000b`, `000d`, `000f`, `0034`
to `003c` and `016a`. Tag `0003` is 16 bytes at page 1 offset 0x12 (descriptor table 0x37894,
flash 0x7f012). It is the frame key: the start copies it to the CCM key buffer (0xae80), the
start of a pairing puts the constant `tado pairing key` there (0xbff0), and the pairing answer
writes the received key to the tag (0xbf5e). Tag `0002` is the AES key that unwraps a received
key. NVM tag `016c` formats the
NVM store and reloads its defaults, `016d` builds the zone bindings again, and the ranges `6000` to
`63ff` and `8000` to `85ff` hold the node and zone tables. The shadow-RAM backend claims `01b5`,
`01b6`, `021a`, `0276`, `0222`, `013f`, `0298`, `0275`, `0291`, `0292`, `0293`, `01d6` to `01d9`
(the endpoints of `z/extui`, 52 bytes each) and `20a0` to `20af`. freedo writes only `0140`,
`0149` and `0158` through `d/dbg2/tlvs` (`dbg2Tags`).

### Pairing

The pairing frame to a joining device is a Data frame under the fixed pairing key
`tado.PairingKey`, not under the network key. It carries a CoAP CON POST (code
`0.02`) from UDP 5683 to 5683 to the bare path `d/pair`, with an empty token,
Content-Format 42 and option 2048 with an 8-byte single-use value. It has no
Uri-Port and no query. The 8 bytes are new on each request and nothing keeps
them. The pairing capture holds three `d/pair`, all from port 5683.

The payload is one TLV with a one-byte tag and a one-byte length. Two forms
exist. Tag `0x12`, length 16, holds the network key in plaintext. The coordinator
also uses tag `0x07`, which wraps the key with a per-device KEK that only the
cloud holds. freedo owns no KEK, so it sends tag `0x12`.

The valve answers `2.04` under the new network key within 30 ms. It keeps its
persistent token and resumes with `auth/token`. It then sends a Router
Solicitation, takes the advertisement, reads `time` and `d/<serial>/config`, and
starts to report. A `d/pair` to a valve that already talks the network key goes
under the network key, and the valve answers `2.03`.

A joining valve talks the pairing key before the `d/pair`: it broadcasts Enhanced
Beacon Requests and Router Solicitations under it. The three MAC command frames of
the captures are all Enhanced Beacon Requests. No capture holds an Association
Request. `tado/beacon.go` rebuilds the three captured request and answer pairs of
the pairing capture byte for byte.

- Request: 27 bytes. It holds FCF `0be8`, the seq of the valve, PAN and address
  `ffff`, the valve EUI, security control `04`, then (sealed) the frame counter of
  the valve, the MAC command `07` and the MAC FCS, and then the MIC. The command id
  sits in the ciphertext.
- Answer: an Enhanced Beacon of 32 bytes. It holds FCF `18ec` (frame type 0, Frame
  Pending set), the next seq of the bridge, PAN `abcd`, the valve EUI, the bridge
  EUI, security control `04`, the next frame counter of the bridge (12905, between
  the downlinks 12903 and 12906), the MAC FCS and the MIC. It has no IE and no
  payload. As in a Data frame, the nonce is `frame[0:13]` and the aad is
  `frame[0:16]`.
- Timing: there is no wake-up train. The answer ends 14, 10 and 9 ms after the
  request ends, so it starts 2.4 to 7.4 ms after it at 50 kBaud. The Enhanced ACK
  of a Data frame ends 6 to 7 ms after it (0 to 1 ms gap). The spread matches the
  commercial listen before transmit (3.97 to 7.81 ms). A request that the sniffer
  received with a bad CRC gets no answer: a wake-up train starts 4 ms later.
- The valve repeats the request every 8.000 s on this channel. Its frame counter
  moves by 7 between two requests, so it sends other frames that the capture does
  not hold. After an answer, its next frame is a Router Solicitation under the
  pairing key, 2.8 s and 1.5 s later. After one answer, it asked once more. The
  reason is open.

During the window, the bridge sends each Router Advertisement twice. Each copy
goes behind its own 254-frame wake-up train. The first copy is under the network
key with Frame Pending set (FCF `59e8`). The second copy is under the pairing key
(`49e8`). The two copies have consecutive seq and frame counter values and the
same payload (four pairs in the pairing capture). The second train starts about
6 ms after the first advertisement ends. The first pair comes before any
pairing-key frame of the valve, so the doubling follows the window, not the
joiner. A Router Solicitation under the pairing key gets the pair within 1.4 s
(three cases). A solicitation 2.8 s after a pair ended gets none, as the 3 s rule
of the Router advertisement section says. One solicitation 3.9 s after a pair gets
none, for a reason that the capture does not show.

The bridge sends `d/pair` ahead of the frames that it holds for the joiner. In the
first window, a `d/config` gets its Enhanced ACK and no CoAP answer. `d/pair` goes
on 2.9 s later. That `d/config` never comes back: a new `d/config` with a new MID
goes on later. In the second window, a Neighbor Advertisement retries under one MAC
seq until its Enhanced ACK, and `d/pair` goes on after it. The capture does not
show when the cloud asked for `d/pair`. So it cannot tell whether `d/pair` waited
for that advertisement.

The joiner restarted its frame counter before both windows (counter 1 after a
higher value). Both commercial `d/pair` frames go on a 21-frame train, on the
anchor of an Enhanced ACK that the joiner sent after that restart.

The bridge firmware learns the joining device in its pair window. While flag
`0x20006e14` is set, `csl_rx_frame_dispatch@0x36088` retries a frame that fails the
network key. The retry uses the key that `pair_target_arm@0x32c50` stored at
`0x20006e04` (default "tado pairing key" at `0x5a884`). A frame that verifies there
tags its sender with key index 2, and `csl_tx_statemachine` secures the frames to
that sender with the pairing key.

freedo does the same while a pair window opened with `POST /api/pair/window` lasts
(at most 10 minutes). A Data frame, a broadcast or an Enhanced Beacon Request that
fails the network key and verifies under the pairing key records its sender in
`GET /api/pair/window`. `POST /api/pair` with no target names the one device of the
open window. While the window is open, `d/pair` goes under the network key only to a
device that the window heard under the network key after its last pairing-key frame.
freedo picks the key when it builds each attempt.

`EnqueuePair` puts `d/pair` ahead of every downlink that is not on the air. When
the daemon builds the next attempt (`pairFirst`), an attempt that the radio holds
(awaitingCSL) finishes first, because the host cannot recall it. Any other downlink
in flight waits behind `d/pair` with its tries, MID and MAC seq. Its answer no
longer closes it, and its next attempt asks again under the same MID. The daemon
dispatches `d/pair` as soon as the radio hands the attempt back, with or without an
Enhanced ACK. A firmware upload owns the queue, so `d/pair` waits for it.

Every `d/pair` attempt carries `CSLBootstrapAlways`. The bridge firmware takes an
anchor that has not missed, and falls back to the full train after one miss
(`anchorForJob`). The host cannot force the full train over a warm anchor without a
firmware change. So a joiner that rebooted after its last Enhanced ACK costs one
attempt.

The answer to the Beacon Request lives in the bridge firmware. A request reaches the
daemon one serial reply after it ends, and the beacon needs one more request. Each
takes about 2.5 ms of USB latency, plus the engine and the receive window. The
commercial gap is 2.4 to 7.4 ms.

With an armed transmitter, the window hands firmware v2.9 the pairing key, the
coordinator EUI and a block of 64 seq and frame counter values (`CMD_PAIRWIN`), and
`GET /api/pair/window` reports `responder: true`. Then every advertisement of the
window goes twice as above, and a Router Solicitation under the pairing key gets
that pair, with the 3 s rule of the network-key solicitations. A bridge before v2.9
answers `0xE0`. The host then sends the beacon itself through the immediate path,
late, and the advertisement stays single. This is not validated on air. The bridge
stops answering at the deadline on its own and keeps its beacon count until the next
`CMD_PAIRWIN`. The daemon closes the window on the bridge within a second of the
deadline and logs that count, as it does on an explicit close.

The key crosses the air in the clear, under a key that every valve shares. So the
commissioning window must stay short and the band must stay quiet.

### Network commands and leaving the network

A "network command" is a value `t` in 1000 to 1008. The valve firmware carries a
handler for them, `coap_res_netcmd_write`@0x224e0: it reads the URI-query `t`
(`coap_msg_uriquery_find_param`, key `t`@0x38be0), converts it to an integer and
branches through a jump table at 0x2258e (disassembly, confirmed with Ghidra
pseudocode).

| `t` | Effect in the firmware | Address |
|---|---|---|
| 1000 | queue a reboot: write reboot reason attr `0148` = `0x20` | 0x225c6 |
| 1001 | mark the running OTA image bits (`ota_image_state_bits_update(1)`) | 0x22642 |
| 1002 | clear the OTA image bits (`ota_image_state_bits_update(0)`) | 0x225ea |
| 1003 | send the OTA image-state report | 0x225f2 |
| 1004 | store the payload length byte, no device change | 0x22646 |
| 1005 | `rxwindow`: `FUN_14fc8(0)` then a radio-table callback | 0x225f8 |
| 1006 | tear the node down, then the 1005 action and enable subsystem `0f` | 0x22608 |
| 1007 | erase the network key: `FUN_14fc8(0x80)`, disable subsystem `0f`, call the key-erase helper @0xbe0c, then mark the OTA image bits | 0x2262c |
| 1008 | `devinfo`: send the device-info report (attr `0260`) | 0x22626 |

The key-erase helper @0xbe0c overwrites provisioning field `0x12`, the 16-byte
network key, with 16 bytes `0xFF` and commits it (`prov_mount_page(1)`,
`prov_field_write(0x12)`, `prov_store_commit`, disassembly). So `t=1007` erases the
stored key. It does not reboot and it does not open the pairing window. A valve that
runs `1007` keeps the key in RAM until the next reset; after the next reset it has no
key and no open window.

`coap_res_netcmd_write` is present but not wired to any received resource in this
image (valve 215.1). Its only reference is one data word at a resource descriptor
0x3acb4, and nothing references that descriptor (Ghidra: no code reference to the
handler, no reference to the descriptor; the constant 0x224e1 appears once in the
image). The path `d/test/v1`@0x38360 is used once only, to enqueue a boot report
(`dispatch_node_enqueue`@0x22068), not to register a receiver. The 19 resources that
the valve registers as CoAP receivers (`coap_dispatch_node_register`) do not include
`d/test/v1`: `d/pair`, `d/config`, `d/reboot`, `d/identify`, `d/lock`, `d/sched`,
`d/fw`, `d/fw/state`, `d/fw/rq`, `d/currentlog`, `d/dbg/st`, `d/dbg/m`, `d/dbg2/tlvs`,
`z/config`, `z/s`, `z/cpe`, `z/extui`, `z/legionella` and the device self node. So a
write to `d/test/v1` matches no receiver and runs no handler.

This matches the plant (2026-10-13): a write to `d/test/v1?t=1007` takes the MAC ack,
gets no CoAP answer, and leaves the key in place; the valve keeps reporting and, after
a `d/reboot`, rejoins with the stored key. On this firmware a coordinator cannot run
network command 1007. freedo sends no network command.

The resources that change pairing, key or factory state:

- `d/reboot` (POST): schedules a reset about 5 s later with reboot reason attr
  `0148` = `0x20` (`coap_reboot_res_init`@0x21358, handler @0x2133c, disassembly). The
  boot path reloads the stored key, so the valve rejoins. No key change. On the plant the valve
  reset about 5 s after the request and was back on the network about 40 s later (2026-10-13).
- The physical button long-press runs `pair_factory_reset`@0x30a9c (disassembly plus
  Ghidra): it wipes the device config records `0xf2`, `0xf3` and `0xf4` to `0xfb`
  (`cfg_wipe`@0xc738), writes `015d`=0 and `015c`=0, sets attr `0270`=1, erases the
  network key (@0xbe0c), then forces a system reset. It also enters commissioning
  through `pair_enter_commissioning`@0xbff0, which installs the shared pairing key and
  opens the window.
- `pair_factory_reset`@0x30a9c and `pair_enter_commissioning`@0xbff0 are reached only
  from the button UI state machine (callers 0x26c6e, 0x27636 and 0x26f26, 0x278ac;
  Ghidra cross-references). No CoAP resource, network command, attribute write or
  reboot reason reaches them. There is no remote way to enter commissioning.

So there is no frame a coordinator can send to detach a valve from the network. The
button is required. A hypothetical working `1007` would make this worse, not better:
it erases the key without a reboot and without a window, so the valve would be deaf
after its next reset until someone holds the button. After the button and the new
pairing the valve reports fault state code 8 (`01a3` = `0x4000`) until it is mounted
again, because the reset clears its calibration (plant, 2026-10-13).

The wall thermostat carries the same resources (`d/test/v1`, `d/reboot`, `d/pair`,
`d/dbg2/tlvs`) and the same network-command jump table (`t - 0x3e8`@0x20de2). Its
`t=1007` branch calls the same key-erase helper (@0xc7fc: field `0x12` = 16 bytes
`0xFF`, commit), and its button factory reset calls that helper too (caller 0x31428,
disassembly). The thermostat mirrors the valve; its network-command receive wiring is
not traced separately.

### Echo and neighbor discovery

A valve sends the bridge an ICMPv6 Echo Request with identifier and sequence
(pairing capture, twice, after pairing). It also broadcasts a Neighbor Solicitation
for the bridge address to its solicited-node group (once). The bridge queues an Echo
Reply with the same identifier, sequence and data. It also queues a unicast Neighbor
Advertisement with flags R, S and O, the bridge address as target and the bridge
EUI-64 as target link-layer address, hop limit 255. It retries each under the same
MAC seq with a new frame counter. The capture holds nine attempts of the
advertisement. freedo builds both answers byte for byte and queues them the same
way.

The engine does not cache the body of an ICMPv6 frame as telemetry
(`TestICMPv6BodyIsNotTelemetry`). `ParseApp` falls back to a TLV-suffix heuristic
when the body is no CoAP packet, and it accepts some ICMPv6 bytes. The EUI-64 of
the source link-layer option in a Neighbor Solicitation starts `00 1b c5 07`. From
its second byte, it reads as tag `1bc5` with length 7 and a value of the 4
remaining EUI bytes and 3 padding zeros, followed by an empty tag `0000`. The next
header, type and checksum of an Echo Request read as `3a80` and a checksum tag.

### Zone read path

`GET h/<home>/z/N/s` gets a `2.05` with an ETag and Block2 0/0/128, and no
Content-Format. This holds for all 21 answers of the app capture. The GET asks for
Block2 0/0/128. The ETag follows the body alone: `107917f7351475a6` answers zones 8,
5, 2 and 1 with one body. freedo answers the same options, with the ETag that
`configEtag` derives from the body.

The body holds the downlink tag order `6160 6180 6020 61e0 [6200] 6240 [6260 6280] 62e0`,
with no `6440` in any captured read. The head is the home state of the moment:

- At home: `6160=1`, `61e0=1` and the program `6200` (app capture: 20.00 C on a room
  zone, 55.00 C on hot water).
- In away, `6160=2`. A zone at the default away temperature gets `61e0=0` and no
  `6200` (heat-demand capture, and the first reads of the app capture). Another zone
  gets `61e0=1` and the away temperature as `6200`.

`6260` and `6280` follow an overlay only: a read with `6240=0` carries neither. `6020`
is 1 on a room zone and 2 on the hot water zone. The cloud answers a valve with the
same shape.

`directZoneReadBody` rebuilds that block for the wall thermostat and for a valve. It
takes the head from `zoneWriteHead` with the pushed home state and program block. It
takes the overlay tags from the zone cache, whose order is the zone-plane one. `6200`
comes from the pushed program, else from the zone cache, never from the requester,
because the thermostat sits in two zones. The rebuilt block matches all 12 valve read
answers of the app capture. The cache echo matches 1.

The thermostat applies a read through `zone_state_read_tlv_cb` (`0x11f38`), which
stores each tag in its zone config. A change of `61e0`, `6200`, `6260` or `6280`
schedules `zone_state_timer_cb` (`0x2d70c`, via `zone_state_on_resource_change`
`0x2d948`). With `6240=0` and `61e0=0`, the callback publishes the zone target `4020`
as 5.00 C on a room zone and 30.00 C on hot water, and `40e0=0`, `4120=0`. The
callback reads the enable from `61e0` when `6240=0`, else from `6260`, and publishes
it on `40e0` and `4120`. It skips a zone whose `6240` is unset (`0x7f`) and publishes
nothing for it. A set `62e0` forces the enable to 0.

`zone_to_circuit_translator_handler` (`0x2df2a`) takes `4020` as the own target of the
thermostat or as the zone setpoint of the circuit lead zone (`4000`). On the hot-water
zone, it stores `4020`, `40e0` and `4120` in cfg `0x199`, `0x19a` and `0x19b`. `40e0`
is the DHW enable. No target path reads `6160`. This comes from static analysis only.
No capture shows the effect.

The device sends the GET with no ETag (`app_node_notify_build`, valve `0x118e4`). The
response handler (valve `0x11984`, thermostat `0x116fc`) writes each tag of a 2.xx
body into its zone config (`zone_state_read_tlv_cb`, valve `0x121c0`). It keeps every
tag that the body omits. So an empty 2.05 and a 2.03 change nothing, and the device
drops a 4.xx or 5.xx.

A zone with no cached block reads the home state and the program block that a zone
rewrite carries (`6160 6180 6020 61e0 [6200]`), then `6240=0` and `62e0=0`, or the
`62e0` that the daemon drives. Every cloud read answer of the app capture, valve and
thermostat, carries `6240` and `62e0` and no `6440`. A thermostat that restarted
holds no `6240`, and `zone_state_timer_cb` skips the zone until one arrives: no zone
target and, on hot water, no DHW enable. Before the daemon pushes a home state, the
read stays an empty 2.05. A zone-plane read of `z/s?lid=N` answered from the cache
takes the same rebuilt block. So does the answer to a proxied read that timed out. The
cache keeps the head of the last write or report, which a later home state leaves
stale.

A write of `h/<home>/z/N/ow` gets a `2.05` with no body. It is the one write resource
that is not answered with `2.04`. The valve sends the report as a CON PUT with no body
when its own detector sees the window open. In the app capture, the report of zone 3
(`62c0` = 900) takes its `2.05` after 1 s. After 2 s, the coordinator writes
`z/s?id=3` with `62e0=1` to the one valve of the zone, with no `6440`. It writes
`62e0=0` 905 s after that write. In an earlier sniff, the wall thermostat reports zone
1 and takes the `z/s?id=1` write with `62e0=1`. The valve of zone 1 gets it only from
the relayed `z/s?lid=1` echo of the thermostat.

A member sends `DELETE h/<home>/z/N/ow` when the `62e0` of its zone drops to 0 from a
source other than the coordinator (valve 0x11bb8, thermostat 0x11930).
`app_node_apply_write` (valve 0x11fc0) sets the report flag only on a write that does
not come from the `z/s` tag handler (0x121c0). The builder sends PUT while the detector
holds the window, DELETE once `62e0` is 0, and nothing while `62e0` is 1. No capture
holds the DELETE. The response handler (valve 0x117f0) clears the flag on any code, so
freedo keeps the `2.05`. The daemon drops the device hold of the zone at once. When the
zone closes, it owes `62e0=0` to the zone writers (`TestWindowDeviceCloseEndsHold`).

Every captured `z/s?id=N` write goes to the one member that publishes `z/N/act`, also
for home or away and block changes. The other members get the block from its relayed
echo. freedo writes the demand reporter alone. It writes every member when the zone has
no reporter or the reporter is offline. freedo keeps the window of each zone in the
daemon: see `internal/daemon/window.go`.

`GET z/p?lid=N` gets the last measures that the zone member pushed, tags `4060`,
`40a0` and `0135` in that order, with a `Max-Age` of 1800 s. The push carries the same
option. `GET z/cpe?lid=N` gets the last heat percent `4160` that the wall thermostat
pushed for that zone, with no `Max-Age`. The thermostat sends the `z/cpe` push as a NON
aimed at the zone member. So the coordinator caches a zone write on the forwarding path
too, not only when the write is addressed to it. The captures hold no `GET z/cpe`: the
served shape follows the push.

A `GET h/<home>/z/N/config` that carries the ETag of the served document gets a `2.03`
with no body, the same ETag and the `Block2` option of the request echoed back. The
`2.03` to `d/config` has the same shape (67 `z/N/config` and 39 `d/config` 2.03 in the
two long watch captures). freedo answers every conditional GET that it validates this
way (`validAnswer`), `c/N/config` and `d/lock` included. The captures do not show those
two as conditional. A GET of the config of a zone that the installation does not hold
gets `4.04` with the `Block2` of the request and no other option (pairing capture).

No captured answer to a direct GET carries Content-Format: `d/config`,
`h/<home>/z/N/config`, `h/<home>/c/N/config`, `h/<home>/z/N/s`, `d/lock`,
`auth/token` and `time`. The 2.05 carries ETag and Block2, except `time` and
`auth/token`, which carry no option. freedo adds no Content-Format to them. The
zone-plane answers (`z/s?lid=N`, `z/p?lid=N`) keep Content-Format 42, as
captured.

### Zone owner, measure and state pushes

These facts come from static analysis of the valve image (V) and the wall thermostat nRF52
image (T). A capture of zones with several members on the commercial bridge confirms a part of
them: see "Capture of 2026-12-03" at the end of this section. All zone-plane
requests come from one protothread (V 0x28824, T 0x27c7c, same structure and constants).

The owner of a zone is the device whose `d/config` `015e` record for that zone has role bit
3. The device stores the role as attribute `6340|slot` and the zone id as `6300|slot`
(`config_doc_tlv_cb`, V 0x1f9a4). A plain member has role `0x05` (bits 0 and 2). The zone
documents name no separate measuring device: role bit 3 selects the device that measures and
controls, and `6040` only names where the others read the measure.

Zone measure:

- Only the owner feeds its own temperature `012d` to `4060|zone` (`zone_child_config_scan`
  V 0x2920c, T 0x28664; translator V 0x29284, T 0x286dc) and runs the zone controller that
  writes `40a0|zone` (`zone_membership_scan` V 0x2b52c, `zone_heat_demand_report` V 0x2b69c).
- Only the owner uses the home plane for the zone: `PUT h/<home>/z/N/act` (V 0x28580,
  T 0x279e0), `GET h/<home>/z/N/s` every 1200 s (V 0x118e4), `PUT` and `DELETE
  .../overlay` (V 0x11d1c) and `.../ow` (V 0x11bb8).
- Every device, owner or member, sends `CON PUT z/p?lid=N` with `4060`, `40a0` and `0135`
  and a Max-Age of 1800 s (encoder V 0x2ecc8) to each `8400` URI and to config URI 0x1d7.
  This path has no role test. It sends after a change of its cached zone value of more than
  0.10 C on `4060` or more than 10 points on `40a0` (0 and 100 always pass), or of more than
  5.0 % on its own `0135` (V 0x2ed40). A member sends the copies of `4060` and `40a0` that it
  took from the owner, with its own `0135`.
- The receiver of `PUT z/p?lid=N` writes `4060|zone` and `40a0|zone` and ignores `0135`
  (V 0x2eabc with callback 0x2e78c, T 0x2d3ec). It answers `2.05` with `62a0`.
- A non-owner sends `GET z/s?lid=N` to `63a0` and `GET z/p?lid=N` to `6040` after a config
  load and every 10 minutes until it gets an answer. A device with role bit 1 and no bit 3
  observes `6040` (V 0x29d28, T 0x28df4).
- A member with role bit 2 and no bit 3 runs a 1800 s watchdog (V 0x2ea74). Each `PUT z/p`
  it receives and each answer to its `GET z/s` restarts it. At expiry `6400|zone` = 0: the
  member reports `0182` = 1 on `d/<serial>/fallback`, feeds its own `012d` to the zone and
  runs its own controller (V 0x30ad8, T 0x31d0c). Its `z/p` then carries its own values.
- The wall thermostat runs the same code: as owner it uses its own `012d`, as member the
  `4060` of the last `z/p` it took, and its own `012d` in fallback.

So the zone temperature and demand come from the owner. A member `z/p` repeats them with a
lag of up to one deadband step. Two different temperatures for one zone mean two devices
that feed `4060|zone`: the owner and a member in fallback, two members in fallback, or two
devices with role bit 3 (inferred).

freedo takes `4060` and `40a0` of a zone from its owner only: the device that the
installation elects (a `015e` record that a device published never overrides it), else the
reporter of a published `015e` record, else the measuring device. A heating zone that a
device owns always has an elected device: the declared reporter, else the declared measuring
device, else a wireless sensor member, else the wall thermostat member, else the first member.
That device alone gets role bit 3 in its `015e` record (`0x0d`, and `0x0b` for a wall
thermostat that is member and heat source of the zone), and the zone document names it in
`63a0` and `6040`. See "Who gives role bit 3". A zone that the coordinator owns and a hot-water zone
keep their own rule. freedo reads the measure from `PUT z/p?lid=N`, `PUT h/<home>/z/N/act` and the relayed
`2.05`. A tag of another member fills in only while the owner has sent none for the offline
limit of a device (`offline_after_sec`, 1 hour by default). A zone with no resolvable owner
takes every sender. `4160` and `0135` keep their sources. freedo logs a warning when a member
that does not own its zone reports `0182` = 1, because that member then feeds its own
temperature to the zone. In a zone that the coordinator owns, every device is a member.

Zone state pushes:

- A device applies every `PUT z/s` body from any peer, tag by tag, with no version and no
  source test, and answers `2.04` (`zone_state_put_handler` V 0x1150c, callback 0x121c0).
  The end of the body writes attribute 0x19f with the peer address and commits
  (`app_node_apply_write` V 0x11fc0).
- A commit sets a pending mask (V 0x28500). The owner has one bit per `8000` URI (16 slots)
  and bit 16 for config URI 0x1d6. A member has bit 0 for the owner URI `63a0` and bit 16.
  The bit of the peer that sent the block is cleared (V 0x28470). The handler stores the peer
  address in attribute 0x19f, and 16 zero bytes when the UDP source port is 4005. A block from
  the owner makes a member send nothing back. A coordinator `PUT z/s?id=N` comes from port
  4005, so it clears no bit: the member then pushes the new block to `63a0` and after it to
  config URI 0x1d6, the `z/extui` tag `01d4` string (V 0x2e610, used only when longer than
  `coap://`). With a device owner, the push goes to the owner and freedo sees it as a relay.
  When the coordinator owns the zone, each member pushes back to it after each write.
- 5 s after the commit the device starts a pass. It encodes the body once per pass, then sends
  `CON PUT z/s?lid=N` to each pending endpoint in turn. Each request blocks the protothread
  until its answer or the CoAP give-up (V 0x28824, `coap_obs_client_fsm_ext` V 0x22dd8).
- CoAP retransmission (V 0x239f4, T 0x2224c): the first timeout is 1281 + rand % 640 ticks,
  doubled each time, 4 retransmissions with the same MID and bytes. With a tick of 1/128 s
  (inferred from the other timers of the image) the first timeout is 10 to 15 s, the last copy
  leaves 150 to 225 s after the first, and the give-up comes 310 to 465 s after it.
- Only a `2.xx` or a `4.04` clears the bit of an endpoint (V 0x11c7c). While a bit stays set,
  the device sends again to the pending endpoints every 8 minutes, with the block it holds then.
  A new commit resets that count.
- So a report of an older block can arrive after a newer write in three ways: a retransmission
  of an old MID (up to 225 s late), a new MID with the old body when an earlier endpoint
  blocked the pass (up to 465 s), and a device that never took the newer block and sends its
  old block again every 8 minutes. A device that receives the older block applies it.
- A wheel change commits when the display session ends (attribute 0x3ed = 0). Only the owner
  sends `PUT h/<home>/z/N/overlay` for it (`DELETE` when `6240` returns to 0), and its `z/s`
  push follows 5 s later. A non-owner never sends the overlay PUT: its change travels as
  `PUT z/s?lid=N` to `63a0`. The same body and CoAP shape leave a wheel commit and a remote
  commit. The device tells them apart only by the query key: `id=` applies each tag at once,
  `lid=` queues the writes and applies them as a local change (V 0x28580, T 0x279e0). So the
  owner treats a `lid=` push that changes `6240`, `6260` or `6280` as a local change and sends
  the overlay PUT or DELETE for it. That includes a stale push: it reverts the owner and
  freedo sees a device overlay or an overlay end.
- A member gets a new block only from the owner push, or from the answer to its `GET z/s`.
- A new MID can carry an old body. An owner pass encodes the body once, so each endpoint after
  a blocked one gets the old body. A member sends to `63a0` first, so its push to `63a0` holds
  its record of that moment: an old body there means the member did not take the newer block
  yet. Its pass toward config URI 0x1d6 can still send an old body.

Stale reports:

- freedo keeps per zone member M the block `held(M)`: the body of the last `PUT z/s` that M
  answered (a coordinator `id=` write, or a `lid=` push that freedo relayed to M), or the body
  of the last `z/s` report of M, whichever is later. A relayed push or a relayed answer to a
  `GET z/s` counts when the Enhanced ACK of M closes the hop, or when its CoAP `2.04` arrives:
  the Enhanced ACK leaves a few milliseconds after the frame, before any CoAP answer. The zone
  keeps the last change of the heating block (`6240`, `6260`, `6280`) and the blocks that
  change and the earlier ones replaced less than 8 minutes ago. A delivered write, a device
  overlay and an overlay end are changes of this kind.
- A `PUT z/s?lid=N` report of a block that a write replaced inside 8 minutes is stale when
  its sender is the zone owner, or when the sender is a member that does not hold the newest
  written block. The window is longer than the 465 s of the longest path above.
- A member that holds the newest block and then reports a replaced block changed the zone
  itself. freedo relays the report and takes it as it takes any other change.
- A stale report of a member is not cached, not relayed and not fanned out. freedo answers
  `2.04` and queues the newest block to the member as a normal coordinator `z/s` write, so
  the device that holds the old block takes the new one. A write of the zone block that
  already waits for the member replaces that rewrite, and `NoAutoQueue` queues none. A device
  overlay or an overlay end of the zone drops a queued or sent rewrite of this kind and
  restates the overlay.
- A stale report of the zone owner is not cached, but it is relayed and freedo queues no
  rewrite: the owner pass can send an old body after the owner took the new block, and the
  owner wheel has its overlay PUT. A zone with no resolvable owner follows the same rule. In a
  zone that the coordinator owns, every device is a member: the measuring device sends no
  overlay PUT.
- After a device overlay, a member that took an older block and pushes it, for example a
  rewrite that it took just before, is stale until it confirms the overlay block. The push does
  not reach the owner, which would take it as a local change over its overlay.
- A retransmission (same source and MID) keeps the verdict of its first copy for 5 minutes.
- After a restart the records are empty, so freedo relays and takes every report as before.
- The `2.04` for a stale report that names a peer comes from the coordinator and not from the
  peer. That answer is not confirmed on air.

Known gaps of the rule:

- The `2.04` of a member is lost: until a later copy of the write is answered, a wheel change
  back to the old block counts as stale.
- Every earlier copy of an old MID is lost and a late copy arrives after the member confirmed
  the newest block: freedo takes the old block as a change.
- For a `lid=` push the record changes a short time after the `2.04` (inferred). A report of
  the old block inside that window comes from a member that freedo holds at the newest block:
  freedo takes it as a change.
- A change that the device makes alone (the `62a0` default block, a timer) counts as a local
  change.

Sync icon:

- The protothread writes attribute 0x17c: 0 when a push pass starts, 1 when no pending bit is
  left, 2 when a pending `z/s` push stays undelivered for 9 to 10 minutes (V 0x28824, T 0x27c7c).
  The value 0 changes no display flag, so only a pass with every endpoint answered clears it.
- A 60 s timer (V 0x28e18) adds one to a counter of each push slot with a pending bit. The
  tenth tick writes 2 (V 0x28df8), so the icon lights 9 to 10 minutes after the push. Each
  eighth tick sets the flag that starts a new push pass of the slot (set at V 0x28e0a, read at
  V 0x288ec). No other code of the valve writes 2 to 0x17c.
- Open: on one plant a valve showed the icon 1 to 2 s after a turn of its wheel (observed, not
  measured). That does not come from 0x17c. Which display state draws it is not traced.
- Wall thermostat: 0x17c = 2 sets bit 4 of the status byte 0x200061a4 and 1 clears it
  (`coap_hvac_attr_write` T 0x25808). At the next display wake that gives status code 9
  (T 0x25068, 0x23c98), and `hvac_ui_state_machine` (T 0x2493c) draws the bitmap at 0x5b862:
  a circle of two arrows.
- Valve: 0x17c = 2 sets display flag +0x6d and 1 clears it (`ui_gva_attr_write_handler`
  V 0x25e70). Display state 6 (V 0x26b9a) runs a one-LED animation while the flag is set. That
  this animation is what the manual calls the sync icon is inferred. Display state 4
  (V 0x26e02) is another waiting animation, shown while the valve holds no valid zone state.
- The icon of a member therefore means that the owner URI `63a0` did not answer its `z/s`
  push with `2.xx` or `4.04` for 10 minutes. On an owner, one `8000` URI is enough. When the
  coordinator owns the zone, `63a0` names the coordinator.

freedo gives each device its own endpoints, as the commercial bridge does (see the capture below).
After a start it reads `z/extui?lid=pzh` once from each declared valve and wall thermostat, one read
each 30 s, and once more after each session request of the device (`auth/token`, `auth/key`). The
device holds the endpoints in its RAM backend (tags `01d6` to `01d9`, static analysis). That a
restart loses them is an inference. A `2.05` answer that holds other endpoints than
`[aaaa::<coordinator IID>]/z/s` and `/z/p`, or none, gets the write of these two. So does `4.06`:
a valve paired again answers it until its first write, and pushes `z/s` to its old owner meanwhile.
Any other answer gets no write, and the next start reads again. A read with no answer goes out again
after 10 minutes, up to 4 reads in a run. The write is daemon traffic: it does not take the
pace of a user command. A read of `z/extui` through the API queues no write. freedo answers `2.04`
to a push that names its own address.

The read ran on the plant of the owner on 2026-12-03, with freedo as the coordinator after a day
under the commercial bridge. Each of the 9 devices answered `2.05` with 134 bytes, the whole
response buffer: `01d4` with `[aaaa::<coordinator IID>]/z/s`, `01d5` with
`[aaaa::<coordinator IID>]/z/p`, 30 bytes each, then 68 zero bytes. The commercial bridge has the
address of the coordinator, so each device held the endpoints of freedo and no write followed. The
write after a read did not run on a plant yet.

Open: the meaning of `62a0` in the `z/p` answer.

Capture of 2026-12-03, on the plant of the owner with the commercial bridge and the cloud, in
receive only. The plant has 6 heating zones: two with two valves, one with the wall thermostat and
a valve, three with one valve. The app API set and ended overlays, switched the home to away and
back, and changed the measuring device of a zone. The capture shows:

- The cloud writes `PUT z/s?id=N` (UDP 4005 to 5683) to one device of the zone: the device with
  the duty `ZONE_LEADER` in the app API. The write leaves the bridge 0.4 to 2.5 s after the API
  call (9 writes) and the device answers `2.04`.
- The owner then sends `CON PUT z/s?lid=N` (UDP 5683 to 5683) to each other member in turn, and
  to the bridge. A valve sent the first push 9 s after its `2.04` (2 writes), the wall thermostat
  19 s (1 write). In a zone with two valves the owner sent three pushes: to the wall thermostat,
  to the other valve and to the bridge. It sent none to its own address, although the zone
  document of the cloud holds it: the `8000` list names the wall thermostat and both valves,
  the `8400` list both valves, and `63a0` and `6040` the leader. The document is the same for
  each member (one ETag).
- The bridge forwards each push in a CSL window of its target, and the answer back to the sender.
  Each member answers `2.04`. A member that took the block from the owner sends no push to the
  owner. It sends one to the bridge.
- The bridge answers `2.04` to a push that names its own address, a median of 0.9 s after the
  frame (35 `z/s` and 297 `z/p` pushes). Tags `01d4` and `01d5` of `z/extui?lid=pzh` hold
  `[aaaa::<bridge IID>]/z/s` and `[aaaa::<bridge IID>]/z/p`: these are the config URIs 0x1d6 and
  0x1d7. After a start the bridge sent `GET z/extui?lid=pzh` to each of the 9 devices, and a `PUT`
  with the two URIs to 4 of them in the first 3 minutes (capture of 2026-12-02).
- `z/p`: the owner pushes to each member and to the bridge. A member answers `2.05` with `62a0`
  in the CSL window of the forwarded frame, a median of 0.04 s after it (104 answers of 3
  valves). A member also sends the copy that it holds to the bridge.
- A device sends a new `z/p` after a step of more than 0.10 C (smallest step 0.11 C, 77 pushes),
  after a step of more than 10 points of demand (smallest step 11, 14 pushes), at a change to or
  from 0 or 100, and after a step of 5.1 % of its humidity (1 push). It repeats the push after
  600 s with no change (7 pushes after 596 to 601 s, owners and members). The repeat is not in
  the static analysis. It restarts the 1800 s watchdog of a member three times in each period.
- CoAP retransmission: 60 of 67 second copies of a `CON` request of a device left 8.0 to 15.4 s
  after the first copy, and the next gap was twice as long (median of 12 requests). The static
  range is 10.0 to 15.0 s, so the tick is 1/128 s.
- A stale push reverts an owner. After the change of the measuring device the old owner still
  sent a `z/s?lid=N` push again. The new owner took it as a local change and sent `DELETE
  h/<home>/z/N/overlay`, which the cloud answered `4.04`.

### Zone measure delivery

When the coordinator owns a zone, it pushes the measure to each member as `CON PUT z/p?lid=N`
with an empty token and expects a `2.05` answer. The rules below follow from the member firmware
(static analysis of the valve image V and the thermostat image T, no run on the target) and from
the log of a plant with 9 members.

Firmware facts:

- The handler of `PUT z/p` is the same code on a valve and on the thermostat (V 0x2eabc,
  T 0x2d3ec). It answers `2.05` with `62a0` in the CoAP answer to the request, so the answer
  is piggybacked. A member that holds the report gate byte at 1 answers `5.03` with no payload.
  `4.00` is for an unknown `lid`.
- The gate byte is 1 from a `2.05` of `d/config` until each zone document that the device
  wants is read. It has no timer. A change of the served flow limit changes the `d/config` ETag
  and starts such a period. The plant log shows `5.03` answers to zone measures for up to 70
  minutes after a re-read of `d/config`.
- A valve acks the push at MAC level at once and can answer the `2.05` seconds to minutes
  later, under the MID of an earlier attempt. The plant log shows 78 late answers for the
  thermostat, with a lag of 1 to 261 s, and median lags of 75 s and 249 s for two valves.
  Where the late answer waits in the firmware is not read. With a device as owner on the
  commercial bridge, the same kind of member answers 0.04 s after the forwarded push (median of
  104 answers, capture of 2026-12-03). So the late answer is not a property of the member alone.

Rules of the coordinator:

- A push attempt whose CSL transmit got a valid MAC ACK and no CoAP answer in the follow window
  ends the round for that node. The next round carries the new value. The outcome is
  `acked-no-answer` in the downlink history. A missing or invalid Enhanced ACK keeps the
  retries of the queue: the member may not have the frame.
- A `2.05` ACK with an empty token and the MID of one of the last 8 pushes to the node within 5
  minutes counts as delivered for that push, also when a newer push to the same zone exists. A
  delivered measure updates no state, so the late answer changes the counters and the history
  only. The answer closes no other write. A push that counted as dropped counts as delivered
  after such an answer, so one push never counts twice.
- A round that ended on the MAC ACK alone counts in `downlink.measure.ackedNoAnswer` and not in
  `downlink.dropped`. A `5.xx` answer other than `5.03` makes the coordinator stamp the push with
  a new MID and track it. The coordinator logs one line when a member acks 10 rounds in a row with
  no answer, and one line when it answers again.
- A `5.03` answer ends the round for that node, with no retry and no new MID: a retry meets the
  same gate. The next round sends a new push.
- The member watchdog is 1800 s and the firmware owner pushes on a change of more than 0.10 C on
  `4060` or more than 10 points on `40a0`, with 0 and 100 always passing (V 0x2ed40). The zone
  option `measure_push` set to `change` uses the same thresholds, with a push at least every 5
  minutes. It is experimental. A device owner on the commercial bridge pushes at each such change
  and repeats the push after 600 s with no change (capture of 2026-12-03). A comment in the zone
  owner code reports a member that went back to its own sensor between pushes 3 to 5 minutes
  apart: that case is open.

### Who gives role bit 3

These facts come from static analysis of the valve image (V), the wall thermostat image (T)
and the bridge image (B), and from captures of the commercial bridge. Bit 3 as `ZONE_LEADER`
is inferred.

- The tado cloud decides. It builds each `d/config` document with its `015e` records. The
  bridge only forwards: B holds no code for `6340`, `6300`, `6020` or `17d`, and no notion of a
  zone owner. The documents, and the answer to each device `GET d/<serial>/config`, arrive
  complete from the cloud.
- The device firmware does not elect itself and has no takeover. The role byte `6340|slot` has
  two writers. The `015e` callback of `d/config` copies the role as received, with no test
  (V 0x1fb06, T 0x1e44a). The default builder writes slot 0 = zone 1, role `0x0d`. It runs on a
  device that has no table, not on a member that lost its owner. `zone_primary_select`
  (V 0x30b88, T 0x31dbc) is not an election: it picks the slot with kind 1 and
  `(role & 0xc) == 4`. The 1800 s watchdog of a valve changes `0182`, not the role.
- Bit 3 is the cloud duty `ZONE_LEADER` (inferred), which is the "Measuring Device" of the app.
  The cloud API describes it as the temperature measuring device of the zone. A heating zone
  has one. The user can change it in the app or with `PUT /homes/{homeId}/zones/{zoneId}/measuringDevice`.
  The tado help article recommends the wall thermostat as measuring device when a room has a
  thermostat and a radiator valve. In the capture of 2026-12-03 the device with the duty
  `ZONE_LEADER` is the measuring device of the app API and the sender of `h/<home>/z/N/act`
  in each of the 6 heating zones. In zone 8, where the capture has the documents, it holds
  `015e` role `0d` and the other valve `05`.
- Captured cloud behavior: a lone valve gets `0d` (zones 2, 3, 10, 15, 16, 17). A thermostat
  with a valve in zone 1 holds `0b01`. A valve that moves into a room that has a device gets
  `0505` and the valve that was there first keeps `0d05`, within seconds of the move. The
  hot-water zone holds `0d00` on the thermostat. The wireless sensor `0d0b` comes from a third
  party coordinator, not from the cloud.
- A change of the measuring device in the app API, in a zone with two valves (capture of
  2026-12-03): the cloud sent `PUT d/config` with the whole new document to both valves, 1.1 s
  and 6.7 s after the API call. The new leader got `015e` = `0d08` and the old one `0508`. Each
  valve answered `2.04`, read `GET d/<serial>/config` with the ETag `ff..ff`, got `2.05`, and
  read `h/<home>/z/8/config` again. While it read, a valve answered `5.03` to a `z/s` and to a
  `z/p` push. The new leader reported `0182` = 0 on `d/<serial>/fallback`, read
  `h/<home>/z/8/s`, and fed its own temperature to the zone 91 s after the API call. The
  change back ran the same way, and the valve that lost the role then sent `GET z/p?lid=8`.
- Not captured: the removal of a leader, and the cloud default when a thermostat or a sensor
  joins a room that has a valve.
- The firmware needs one holder of bit 3 in each heating zone and does not check which device
  it is.

The rule that freedo uses in a heating zone that a device owns:

1. The declared reporter.
2. The declared `measuring_device`.
3. A wireless sensor member (a sensor without bit 3 gives the zone nothing).
4. The wall thermostat member.
5. The first member. Members keep the order in which they entered the room, as the cloud keeps
   the device that was in the room first.

Steps 3 and 4 are an inference from the tado recommendation and the captured plant. A lone
member is the elected device whatever its kind. freedo gives the same device bit 3, `63a0` and
`6040`. The election is computed from the installation. When the elected device leaves its
zone, by a member change or a device removal, the next reload elects again and writes the new
`015e` records: the firmware does not take over.

### Bridge as a tunnel

These facts come from static analysis of the bridge image (B), the valve image (V) and the wall
thermostat image (T). The capture of 2026-12-03 shows the hop to a sleeping target: the bridge
sends the forwarded frame after a wake-up train, in a CSL window of the target. The forwarded
copy left a median of 0.6 s after the frame of the sender for `z/p` (86 frames) and 1.0 s for
`z/s` (29 frames), with the same MID, token and body.

- The bridge is a UDP tunnel on port 4005 (`relay_udp4005_open` B 0x247d4). `udp4005_rx_cb`
  (B 0x31458) does not parse a datagram: it sends the source address, the source port and the
  payload to the cloud. `wss_relay_event_cb` (B 0x2482c) takes the destination, the port and the
  payload from the cloud and sends the payload unchanged from port 4005, one datagram for each
  cloud message. It keeps no state, no MID, no timer and no retry. So each CoAP message that a
  device receives from port 4005 is a cloud document: `PUT d/<serial>/config`, `PUT z/s?id=N`
  and each answer to a device `GET`.
- The relay between two devices is IPv6 forwarding (`uip_process` B 0x2c6d8), not a CoAP proxy.
  It takes the hop limit minus 1 and sends. MID, token, path, query, options and payload are
  not read. A hop limit of 1 or less gives ICMPv6 type 3 code 0 to the sender (B 0x2c94e). A
  datagram over 1280 bytes gives ICMPv6 type 2 with MTU 1280 (B 0x2c93a). The bridge sends no
  CoAP answer for the target: the sender gets the MAC ACK, and the answer of the target comes
  back on the same path (inferred).
- The bridge answers `2.04` in every case to a `PUT z/s` or `PUT z/p` addressed to itself
  (B 0x42b08, 0x42bc4). It gives its URIs to a device with `PUT z/extui`: `01d4` is
  `[bridge]/z/s` and `01d5` is `[bridge]/z/p`.
- The bridge holds no device ETag and no re-read logic. It builds no request on a device
  `d/config`. It holds no zone, role or owner table: the cloud elects the device with bit 3.
- Any `PUT d/config` to a device, with or without payload, means "read the document again"
  for every device kind. The handler sets a one-byte flag, writes `ff..ff` to `015a` and
  answers `2.04`, or `2.31` with a Block1 echo when more blocks follow (valve
  `config_block1_upload_handle` V 0x1f8ec, thermostat T 0x1e230, bridge B 0x3528c). A second
  `PUT` before the `GET` changes nothing. The cloud decides when to send it. After a change of
  the measuring device it sent the `PUT` with the whole document to each device of the zone, 1
  to 7 s after the API call (capture of 2026-12-03). Its rate limit is not known.
- A `4.xx` or `5.xx` answer of a device goes to the cloud, or to the other device, unread. The
  bridge does not retry, drop, trigger or report. Its own `PUT z/s?lid=N` treats a `4.02` as
  a `2.04`.
- A device `PUT d/<serial>/fallback` (tag `0182`) goes to port 4005 and the cloud receives it
  unread. The bridge has no code for `0182`, `0181`, `6400`, `63a0`, `6040` or `6340`.

So the election, the re-read triggers and the reaction to `0182` are cloud decisions. freedo
holds the cloud role and takes them over. It pushes each changed `d/config` document at once:
a wall thermostat or a wireless sensor, which takes a document only on its own `GET`, gets
the re-read trigger, and a valve gets the `d/config` write. A valve with no known logical id
cannot take the write, so it gets the re-read trigger too. A `4.00` or `4.02` answer to a
write that arms or ends an overlay timer makes freedo close that timer and queue the re-read
trigger.

### Zone with no device that has role bit 3

These facts come from static analysis of the valve image (V) and the wall thermostat nRF52
image (T). No capture confirms them. A statement marked (inferred) comes from the code
structure and not from a traced path.

Answers of `PUT z/s` and `GET z/s`:

- `PUT z/s` answers `4.02` in two cases only (`zone_state_put_handler` V 0x1150c, T 0x11284).
  The query is bad: no `id` and no `lid` key, a value longer than 3 characters, or a value
  that is not decimal (`lid` also takes `pzh` and `pzw`). Or the zone id is not known. T
  searches the id in the first `cfg 0x17d` entries of its table. V needs `cfg 0x17d` not 0
  and the id equal to its active zone id.
- The handler reads no role bit, no zone kind and no option other than Block1. A TLV parse
  error sets 0x82, but the handler then overwrites it with `2.04` or `2.31`. It answers `5.03`
  when the report gate byte is 1.
- `4.00` comes from `GET z/s` (T 0x113b4) and from `PUT z/p` (V 0x2eabc, T 0x2d3ec), for the
  same two failures. The `z/cpe` handler is not traced.
- Each `015e` record n of `d/config` writes `6300|n` (zone id), `6340|n` (role) and map[n]
  (zone id). The callback does not test the role (V 0x1f9a4, T 0x1e432).
- The device takes the table of `d/config` when `015c` is not 0, the record count is not 0 and
  one record has a zone id other than 0. It then writes `cfg 0x17d` = record count. If not,
  it calls the default builder (`config_report_response_handle` T 0x1e4b4). The default
  builder writes slot 0 = zone 1, role `0x0d`, kind 1, `cfg 0x17d` = 1. A thermostat with
  hot water gets role `0x02` for slot 0 and slot 1 = zone 0, role 4, kind 2 (T 0xad28,
  V 0x1fe2c). It also runs at boot when `015c` is absent and at factory reset.
- So a zone that has a `015e` record on a device never makes that device answer `4.02`,
  whatever the role bit. A device answers `4.02` when its table holds no such zone: an older
  document, or the default table.

Pending mask by role (`coap_report_subscription_state_update` V 0x28500):

| Role | Pending mask |
| --- | --- |
| bit 3 | `0x1ffff`: the 16 `8000` URIs and bit 16 |
| bit 0, no bit 3 | `0x10001`: bit 0 is `63a0`, bit 16 is config URI 0x1d6 (the `z/extui` tag `01d4`) |
| no bit 0 | 0 |

A valve with role `0x05` and a thermostat with role `0x03` push to `63a0` and to the `z/extui`
URI only. Only `2.xx` or `4.04` clears a pending bit (V 0x11c7c: `0x84` clears, any other
code with bit 7 keeps the bit). After 10 minutes attribute `0x17c` = 2 lights the sync icon
(V 0x28824). So a `4.02` from the receiver keeps the icon on the device that pushed. When
`63a0` names a device with no role bit 3, that device pushes to its own address. The push
loop has no test for the own address. Whether that request gets an answer is not traced.

A heating zone with no role bit 3 is not valid for the firmware:

- Only a slot with kind 1 and role bit 3 feeds the own sensor `012d` to `4060|zone`
  (`zone_child_config_scan` T 0x28664, V 0x2920c). With no bit 3, no device measures the zone.
- A valve with role bit 2 and no bit 3 starts the 1800 s watchdog (`zone_binding_rebuild`
  V 0x282f4). Only a `PUT z/p` for its zone (V 0x2eabc) or an answer to its `GET z/s`
  restarts it. A `z/p` push needs a change of the cached zone value (V 0x2ed40).
- With no measuring device the values do not change and the pushes stop (inferred). Each valve
  then reaches the expiry, reports `0182` = 1, feeds its own sensor and runs its own
  controller. Its `z/p` brings the other members back, then the cycle repeats.
- A thermostat with role bit 1 and no bit 3 (`0x03`, `0x02`) gets an observe slot on `6040`
  (`coap_observe_config_load` T 0x28d24) and a fallback record, `(role & 0x0a) == 2`
  (`fallback_manager_process` T 0x31954). If `6040` names a device with no fresh measure, or
  the thermostat itself, the slot gets no notification (inferred).
- Every captured heating zone has one device with role bit 3: `0d0a` for a reporter valve,
  `0b01` for the wall thermostat that is the heat source of its own zone, `0d0b` for a
  wireless sensor. The firmware default is `0x0d`. The only mode with no device that has bit 3
  and still works is the coordinator as owner.
- A wall thermostat that is member and heat source of the zone has role `0x0b` when it is the
  device that `63a0` names, as captured. It has `0x03` when another member holds bit 3.

Fallback of the wall thermostat after a `d/config` reload:

- `0182` on the thermostat is the mode byte of the fallback manager. `zone_demand_apply`
  (T 0x316cc) runs at each write of `6400|z`. A value 0 sets the zone bit in `0181`. At the
  first bit, `zone_mode_validate` (T 0x31498) gives mode 1 (hold) when each record holds a
  valid `4060` and `40a0`, else mode 3 (frost).
- The observe module writes `6400|slot` (T 0x28bb0). `coap_observe_config_load` resets all
  slots after a reload. Each zone then stays in fallback until its first notification from
  `6040`. With no elected device, or an elected device with no fresh measure, that
  notification does not come (inferred). The `4.02` path never writes `6400`.

Tag `0182` on `PUT d/<serial>/fallback` of a valve:

- `coap_zone_ctrl_attr_write` (V 0x30ad8) writes it at each write of `6400|zone`. `6400` = 0
  gives `0182` = 1 and `0181` = `1 << zone`. `6400` = 1 gives `0182` = 0 and `0181` = 0.
- Mode 1: the watchdog expired and the valve runs the zone on its own `012d`. Mode 0: the
  valve follows the zone values again. A valve that reports mode 0 after 30 minutes with no
  `z/p` from a peer reports the end of a fallback, not a fault of the zone.

### Delta reports

Every report resource (`hvac/mon`, `d/*/sen`, `d/*/act`) sends only the
attributes that changed. Frame-length deltas prove it. The emulator must not
assume full snapshots.

The thermostat also sends a report group again when a stopwatch expires, with no change
(static analysis of the nRF52 image: the report pump `FUN_0000e6dc` reloads 0x38400 ticks).
At 128 Hz that is 30 minutes. A capture of 2026-12-03 shows the repeat: two `hvac/codes` reports
with the same value 1788 s apart, so the tick is 1/128 s.
That the stopwatch covers the `hvac/mon` group as well as `hvac/codes` is an inference.
If both hold, two `hvac/mon` frames of a healthy plant are at most 30 minutes apart.
Measured on the owner's plant in winter, with a continuous demand: 140 `hvac/mon` reports
from 05:07, longest gap 17.5 minutes. There is no measurement for an idle plant: the repeat
may not cover `hvac/mon`, and an idle boiler may send none for hours. The daemon sets
`DataStale` only while a circuit demands heat, after 70 minutes without a changed value: two
missed repeats and a margin.

### Flow limit

Tag `2040` is the heating flow limit of a circuit: a big-endian uint16 in centi-degrees
(`12c0` = 48.00 C in every capture). The wall thermostat GETs it from
`h/<home>/c/<N>/config`. At HVAC init it writes the value as the OpenTherm MaxTSet (id 57), for
the circuit that its `015e` role selects. The STM32 divides the value by 100 and keeps whole
degrees (0x0800cb14): the fraction is lost. The same whole degree caps the control setpoint
(OpenTherm id 1). The read-back of the applied value arrives as tag
`046f` in `hvac/config`. Tag `0471` in `hvac/config` is the DHW setpoint upper bound (OpenTherm
id 48, centi-degrees, 60.00 C in the reference installation), not a CH bound. No tag carries the
CH bound (OpenTherm id 49). The thermostat does not clamp the limit against it: the boiler
enforces its own maximum.

freedo serves no `2040` to a circuit while `flow_limit_c` is unset and nothing manages the
circuit. The thermostat then writes no MaxTSet (0x0800b606). It caps its control setpoint at
the upper bound of OpenTherm id 49 that the boiler reports, or at 70 C when that bound is not
valid (0x0800b3c4). freedo serves the limit as set, in whole degrees, inside the window of the
daemon (30 to 75 C).

### Boiler link tags

These `hvac/mon` and `hvac/config` tags carry the boiler state. The Fact column names the
OpenTherm data id that the thermostat reads.

| Tag | Name | Resource | Fact |
|---|---|---|---|
| 0457 | `flame_on` | `hvac/mon` | OT0 slave status, bit 3 (flame) |
| 0458 | `flame_current_uA` | `hvac/mon` | OT36 flame current. The wire value is in 0.1 uA |
| 046c | `dhw_storage_tank` | `hvac/config` | OT3 high byte, bit 3: the boiler has a hot water storage tank |
| 046d | `dhw_instantaneous` | `hvac/config` | the complement of `046c` |
| 0471 | `dhw_setpoint_max_C` | `hvac/config` | OT48 high byte, the upper bound of the DHW setpoint |

Tag `0460` in `hvac/codes` carries the fault and diagnostic codes, one TLV each. The thermostat
coprocessor builds attribute `0478` as `(OT5 low byte << 16) | 0xffff` when the boiler reports
a fault and answers OT5, as `0xff00ffff` when it reports a fault without answering OT5, and as
`0xffffffff` with no fault (STM32 0x0800b840). The STM32 keeps the high byte of OpenTherm id 5
(service request, lockout reset, low water pressure, gas or flame fault, air pressure fault,
water over temperature) to itself: no attribute holds it, so no report tells low water
pressure. It builds attribute `0479` as `0xffff0000 | OT115`
(0x0800b9f2). The radio side sends each attribute as tag `0460` and skips `0xffffffff` and
`0x7fffffff` (nRF52 0x26ab8). The decode rule: high half `0xffff` is a diagnostic code in the low
half, high half `0xff00` is a fault with an unknown code, any other value is a fault with the
code in the high half. The value is a big-endian u32 of 1 to 4 bytes, because the TLV writer may
drop leading zero bytes. A value of 0 or more than 4 bytes counts as a fault with an unknown code.

What the wall thermostat sends on a boiler fault (static analysis of the STM32 and nRF52
images, no capture):

- The thermostat reports a fault only when the boiler sets bit 0 (fault) of the OpenTherm
  id 0 slave status. The STM32 keeps that bit in its context (ctx+0x146) and no `hvac/mon`
  tag carries it: only the flame bit leaves, as `0457`. A boiler that shows an error on its
  own display and keeps bit 0 at 0 produces no report at all.
- On a change of attributes `0478` to `047f` the radio side sends the `hvac/codes` group as
  a CON PUT, with `015d` and one `0460` for each attribute that is not `0xffffffff`. It sends
  the group again each time the 30 minute stopwatch expires.
- A lost OpenTherm link freezes every `hvac` value, the fault bit included, at its last
  reading: the transaction state machine gives up after 0x78 tries (`hvac_ot_txn_sm`
  @0x0800bfdc) and changes nothing. A frozen plant sends the same values, or no report.

### Boiler energy

The energy estimate (`internal/daemon/boiler_energy.go`) reads two `hvac/mon`
values and the time of the last `hvac/mon` frame.

- `0452` is the relative modulation in percent (`0x0035` = 53). `0457` reads 1
  while the burner runs and 0 after, and no other value appears. The 15-minute
  aligned capture holds three burns with the hot-water temperature (`045a`)
  falling from 48 to 34 C, and `0457` stays 0 or 1 there too. No captured tag
  tells heating from hot water, so each counter is a total.
- The modulation spans the output from the boiler minimum to its maximum. The
  burner stays on (`0457` = 1) with `0452` at 0 for 32 s in the 15-minute aligned
  capture, and at 3 % for 120 s in the heat-demand capture.
- The heat-demand capture holds 17 `hvac/mon` frames in 223 s while the burner
  ran. The gaps are 4..48 s, and `0458` is in 11 of the frames. The modulation
  alone stays unreported for up to 120 s. The 15-minute aligned capture holds gaps
  of at most 29 s inside a burn. Between burns the frames stop (94 s, then 280 s).
- No catalogue tag is decoded as the boiler capacity (OpenTherm id 15). `046e` and
  `0470` are the only 2-byte `hvac/config` tags without a name, and the captures
  hold neither. The maximum output is a configuration value.
- The reference boiler lists `044d`, `044f`, `045e` and, in `hvac/maint`, at least
  `0464`, `0466` and `0468` as unsupported (the decoded log cuts the first byte of
  the `hvac/maint` list). Its `0465` and `0467` read 0. `GET /api/boiler` shows
  `BurnerStarts` and `BurnerHoursMin`, null on such a boiler.

### Zone config document

The coordinator serves `h/<home>/z/10/config` as three RFC 7959 blocks of 128 bytes
under one ETag `6ddcb9dc8da3b865`. Blocks 0 and 1 travel 6LoWPAN fragmented over two
Data frames each. Block 2 fits one frame. The 313 reassembled bytes match what
`BuildZoneConfigDocument` emits for zone 10 (`TestZoneConfigDocumentMatchesCapture`).
Member order changes the bytes, so the installation store must keep it.

| Tag | Name | Type | Meaning |
|---|---|---|---|
| 6020 | `zone_kind` | uint8 | zone kind: 1 heating, 2 hot water |
| 63e0 | `zone_cfg_state` | uint8 | the document always carries 1 |
| 63a0 | `zone_owner_uri_s` | string | owner endpoint, the elected demand reporter |
| 8000 | `zone_member_uri_s` | string | one entry per zone member |
| 8400 | `zone_report_uri_p` | string | where each device sends `PUT z/p?lid=N`, the zone measure |
| 8200 | `zone_cpe_uri` | string | where a valve takes the heat percent `4160` |
| 6040 | `zone_measure_uri_p` | string | where a device reads the zone measure (`GET` or observe of `z/p`) |
| 6060 | `zone_circuit` | uint8 | zone to circuit binding, `01` in the capture. Absent for a heating zone with no circuit |
| 6080 | `zone_cfg_6080` | uint16 | controller gain Kp, 1000 by default |
| 60a0 | `zone_cfg_60a0` | uint16 | controller gain Ki, 500 by default |
| 60c0 | `zone_cfg_60c0` | uint16 | controller gain Kd, 1500 by default |
| 60e0 | `zone_cfg_enable` | uint8 | open window detection: 0 off, 1 on |
| 62c0 | `zone_open_ivl_sec` | uint16 | open window duration in seconds, 900 by default |
| 6380 | `zone_refresh_ivl_sec` | uint16 | 900 seconds, the open window report timer |

A heating zone with no circuit gets a document without `6060` and without the heat source
among the `8000` members. Valves and a wireless sensor run this document on air. With `no_boiler`
off, the install check states that such a zone falls back to circuit 9, whose demand nobody
publishes.

Every URI tag holds the ASCII form `coap://[<ipv6>]/z/<resource>` of one
member endpoint. The 0x8xxx tags are indexed containers: one TLV per member,
in membership order.

Tags 6080, 60a0 and 60c0 are the gains of the zone controller. The valve
(`zone_ctrl_pid_init`@0x2b5f8) reads them with no clamp. `ctrl_pct_update`@0x31970
gives the heat percent `40a0`, clamped to 0..100:

`Kp*(SP-T)/2000 + Ki*integ/30000 - Kd*(T-Tref)/2000`

The formula works in centi-degrees. `integ` is clamped to `0..3000000/Ki` (0 when Ki
is 0). `Tref` is the zone temperature about 10 minutes earlier. The init zeroes the
controller state, integrator included. The valve runs it after each 2.05 of this
document (event `0x16d` from the response handler at 0x10ea8), not after a 2.03.

The valve re-reads this document after each `d/config` check. A 2.03 of the hourly
conditional GET clears the fetch flag (`app_node_view_reset`@0x29780), and the next
GET carries the ETag of the document that the valve holds (`0x6000|zone`). The
heat-demand capture shows the pair, `d/config` 2.03 then `h/<home>/z/N/config` 2.03,
one second apart. A new ETag therefore reaches the valve within an hour with no
write. The motor state machine subscribes to no event of this path (list at
0x37724), so the document alone should not home the motor. No capture confirms it.

The wall thermostat holds the same controller (`zone_ctrl_pid_init`@0x2a44c). It
reads the gains only when its zone control is switched (`6400|zone`).
`app_report_interval_get`@0x1189c reads tag 6380 as the period of an open window
report timer (default 600), not as a document refresh. freedo keeps the gains per
zone in `options.zone_pid` (`PATCH /api/install/zones/{n}` field `pid`).

Open window detection needs no `z/s` write. A change of the setting rewrites this
document under a new ETag. `60e0` carries the enable. `62c0` carries the duration in
seconds: 900 by default, with 1200 and 600 observed. freedo keeps the two values per
zone, in the `zone` row and on the `/api/install` zone. The coordinator then PUTs the
unchanged `d/config` document to the valve. This makes the valve read
`d/<serial>/config` and `h/<home>/z/N/config` again.

The window-open state of the zone plane is a different tag, `62e0`. Tag `62c0`
appears in this document alone, but `tado/tlv.go` names it `open_window_zone` outside
the document. `tado.ResourceOf` reads the resource from the request URI. For a
response, which repeats no Uri-Path, it reads the resource from the marker tags
`63a0`, `63e0`, `6040` and `6380`.

### Open window detection in the device

The valve runs its own detector, `open-window-detector`@0x38a54. It watches two
attributes, the raw sensor temperature `012e` (centi-degrees) and the humidity `0135`
(deci-percent), through a report subscriber (`config_evt_apply`@0x2a738, attr list
`012e 0135`@0x38a6a, disassembly). It keeps a short ring of recent samples, 3 deep for
temperature and 2 deep for humidity, and pushes a new sample each time the device
reports one. A 900 s timer (`0x1c200` ticks at 1/128 s) re-arms the node and samples
again, so the ring advances at the report cadence and at least every 900 s.

The decision runs on each new sample (the state machine at 0x2a5f0, disassembly). It
compares the newest raw temperature to the previous sample and to the one before, and
the humidity the same way:

- temperature fall to the previous sample of more than `0x14` = 20 centi-degrees
  (0.20 C);
- temperature fall to the sample before that of more than `0x1e` = 30 centi-degrees
  (0.30 C);
- a humidity step of `0x13` = 19 deci-percent (1.9%).

Any one of these sets attribute `021c` = 1 (`open_window_detected`, write @0x2a6fe).
The decision reads no setpoint and no heat-demand flag, so detection does not need the
valve to be heating at that moment (disassembly).

The enable is zone tag `60e0` (`h/<home>/z/N/config`, 1 on, 0 off). The duration is
zone tag `62c0`, 900 s by default (`docs` above, and `tado.ZoneOpenWindowDurationSec`).
freedo serves `60e0` = 1 by default. A change of either tag rewrites `d/config` under
a new ETag, which costs one homing stroke per valve, so the setting must not be toggled
right before a test.

Reproduction on a plant: with detection enabled, drop the valve's own sensor by about
0.3 C across a few consecutive reports. Cold air or an open window aimed at the valve
head, enough to move its reading 0.3 C within a few minutes, is the reliable trigger. A
slow whole-room cooling where each sample step stays under 0.20 C may never trigger,
because the test is sample to sample, not cumulative.

On a trigger the valve sends a CON PUT `h/<home>/z/N/ow` with no body (valve 0x11bb8
builder, disassembly). The coordinator answers `2.05` and, as the app capture shows,
writes `z/s?id=N` with `62e0=1` to the one member that reports the zone, with no
`6440`. `62e0=1` makes the zone target publish its enable as 0 (`zone_state_timer_cb`,
"a set `62e0` forces the enable to 0" above), so the valve stops calling for heat and
closes. The other members of the zone do not follow by themselves: they get `62e0`
only from the coordinator, or from the relayed `z/s?lid=N` echo of the member that
took the write. freedo drives this in `internal/daemon/window.go`
(`takeWindowReports`): a device report opens a `windowDevice` hold for the `62c0`
seconds of the zone and owes the reporter a `62e0=1` write.

Ending the window early from the coordinator:

- The frame that ends it is the same `z/s?id=N` zone write with `62e0=0` and no
  `6440`, sent to the member that holds the zone. It re-enables the zone target, so
  the valve calls for heat again at once. freedo already builds this frame
  (`tado/build_coap.go:347`, the `62e0` byte; the engine writes it on a close).
- The valve does not fight a coordinator `62e0=0`: `app_node_apply_write`
  (valve 0x11fc0) sets the report flag only on a write that does not come from the
  `z/s` tag handler, so a coordinator `z/s` write makes the valve neither re-report nor
  reopen (disassembly). It reopens only if a fresh temperature fall fires the detector
  again, so the early close holds once the temperature has recovered.
- The `windowDevice` hold ends at the `62c0` deadline (`tickWindows`,
  `internal/daemon/window.go`), on a device close report (`takeWindowReports`), or on a
  reset. `POST /api/zones/{n}/window` with `{"open": false, "reset": true}` drops every
  source of the zone, the `windowDevice` hold included, and writes `62e0=0`
  (`TestWindowResetEndsDeviceHold`). Without `reset`, a close ends the `windowExternal`
  source only and leaves a device-detected window open. See [API.md](API.md#window). No
  reset of a detected window ran on a plant.

Test risk: a `z/s` write that carries `62e0` carries no `6440` and does not restate the
program, so it takes no new ETag and rewrites no `d/config`: it costs no homing stroke.
The only motor movement is the valve closing when `62e0=1` suppresses heat and opening
again on `62e0=0`, which is ordinary setpoint following, not a calibration. The test
needs no `d/reboot`. The one expensive step to avoid is toggling the `60e0` or `62c0`
setting, which rewrites `d/config` and homes the valve.

The wall thermostat carries the same detector (`open-window-detector`@0x5affc) and
reports the window the same way. The app capture shows the thermostat reporting zone 1
open and the coordinator writing `z/s?id=1` with `62e0=1`; the valve of that zone gets
it only from the relayed `z/s?lid=1` echo of the thermostat. The thermostat detector
internals are not traced separately.

### Offset and telemetry

- Offset: `PUT d/config` tag `0140`, signed centi-degrees. `0140 = 012d -
  012e` (calibrated minus raw). App offset and Home Assistant offset are
  byte-identical on the wire and both trigger a full valve stroke. A
  setpoint change (overlay `z/s`) does not stroke.

The catalogue names the motor telemetry of `d/*/act`, the dial and light readings of the
wall thermostat and the valve, the fault report of `d/*/err` and the three constants that carry
no confirmed meaning. A name with a tag suffix
marks a role that the capture shows but does not resolve.

| Tag | Name | Type | Fact |
|---|---|---|---|
| 0265 | `valve_travel_0265` | uint16 | travel counter, paired with `0294` |
| 0294 | `valve_travel_0294` | uint16 | travel counter, paired with `0265` |
| 028d | `valve_travel_delta` | uint16 | `0265 - 0294` in every frame that carries it |
| 0273 | `motor_load_mV` | uint16 | ADC reading under motor load in mV, raw*1875/1000 (@0x1d684). Two readings of 2149 or less set fault code 13 (@0x1d618). The captures show it 150 to 250 mV below `0162` |
| 027c | `motor_run_min_mV` | uint16 | lowest averaged reading of the last motor run, same scale as `0273`. Reset to 0xffff after each report (@0xf0b0..0xf110) |
| 0137 | `dial_clicks` | uint | detent clicks counted in the last user interface session, unsigned. Quadrature decoder on P0.25 and P0.26 (@0x2d224), counter at 0x254ac, reset after each report (@0x25038) |
| 027a | `dial_pins` | uint | raw encoder pin state at report time: bit 0 = P0.25 low, bit 1 = P0.26 low. 0 at a detent |
| 0136 | `ambient_light_pct` | uint | ambient light of the valve, 0..100 %. SAADC reading, x*100/3550 capped at 100 |
| 0280 | `valve_const_0280` | uint16 | 1786..1794, near constant |
| 01a3 | `device_fault_word` | uint32 | `d/*/err` fault word, `0` = no fault; bits below |
| 0161 | `sen_0161` | uint16 | one sample of 6205 in a thermostat `d/*/sen` |
| 021a | `dcfg_const_021a` | uint16 | `d/config`, always `0000`, no store backend |

Tag `01a3` is one RAM word in the valve (0x20003850) and in the wall thermostat
(0x20002090). Both images hold the same code for it. A set helper (valve @0x108d8,
thermostat @0x106e0) and a clear helper (@0x1094c, @0x10754) change single bits, and
each change sends `d/*/err`. Byte 1 of the word holds a state code from the interface
module of the device, and no flags. The constants in `tado/tlv.go` name the flags, the
mask and the state codes, and `tado.DecodeFaultWord` splits a word into communication
warnings, device warnings and faults. Addresses in the table are valve first, thermostat
second.

| Bit | Constant | Set when |
|---|---|---|
| `0x02` | `FaultNoNeighbour` | the 60 s check (@0x2e188) finds no IPv6 source address or no neighbour |
| `0x04` | `FaultStoreWrite` | the attribute store refuses a write in the common attribute set path (@0xd902, @0xe116). No code clears the bit, so it stays until a reboot |
| `0x08` | `FaultConfigWrite` | a write of a persistent configuration record fails 3 times, or the write of a default record fails (@0xcc94 and @0xccdc, @0xd694 and @0xd6dc). No code clears the bit |
| `0x80` | `FaultNoConfigAnswer` | the valve got no answer to its own `d/config` GET for 90 min (timer 5400 s, cleared by any answer code in `config_report_response_handle`@0x1fb70), and from boot until the first answer |
| `0xf800` | `FaultStateMask` | state code of the interface module, `(word >> 11) & 0x1f`. The valve motor writes attribute `0fa3` = code `<< 3`, and an observer copies it into byte 1 (@0x108f8, @0x10700). Bits `0x0700` always read 0. The OpenTherm interface module of the wall thermostat never writes `0fa3`: its driver descriptor (STM32 @0x0800ccc4) holds 0 at +0xc, so the state code of a thermostat stays 0 |
| `0x100000` | `FaultStackLow` | the stack check finds 32 units or less of free stack (@0x2e2d8, @0x2cc2a). No code clears the bit |
| `0x200000` | `FaultIgnored` | no code sets the bit. The `d/*/err` serializer clears it after a report that carries it (@0x20712, @0x1ee66) |

Bits `0x02` and `0x80` describe the radio link. A missed hourly GET on a weak link sets
`0x80`, and every answer to the `d/config` GET clears it, a `2.03` as well as a `2.05`
(`config_report_response_handle`@0x1e4b4 of the thermostat clears the bit and starts the
timer again at its entry). No boiler value reaches the code that sets `0x80`: it can be on
while the boiler runs. The daemon reports them as
`commsWarnings` (`noNeighbour`, `noConfigAnswer`) in `/api/health` and
`/api/nodes`, and keeps `fault` false for them. The flags `0x04`, `0x08` and `0x100000`
are the faults `storeWrite`, `configWrite` and `stackLow`. The daemon ignores `0x200000`.
A bit outside this table is the fault `unknown`. `faultWord` keeps the raw word.

The state code of the valve comes from the motor state machine
(`hvac_therm_interface_valve`, state byte at 0x2000922f, published @0xa340). The code
is one value: `0x4000` is code 8. Each motor move and each calibration
writes the code again, so a later successful move or a calibration start sets it to 0.
After a failed move the valve waits `0276` seconds (default 600) and tries again.

| Code | Word | Set when |
|---|---|---|
| 0 | `0x0000` | a move ends at its target, or a calibration starts or ends without a remark |
| 1 | `0x0800` | calibration fails with error 1 after the last attempt: the search finds no contact with the valve pin |
| 2 | `0x1000` | calibration fails with error 2: the closing move finds no end stop |
| 3 | `0x1800` | calibration fails with error 3: the travel between pin contact and end stop is below 300 steps, or the motor stops in an early phase |
| 4 | `0x2000` | calibration ends and is accepted with a travel of 300 to 899 steps, after the last attempt |
| 5 | `0x2800` | the low-voltage sequence of code 13 ended its reference move |
| 6 | `0x3000` | calibration fails with error 6: the voltage check refuses the start, or the motor driver is not ready |
| 7 | `0x3800` | the voltage check refuses or stops a move (supply at 1699 or less during the move, or code 13 is latched), or the motor driver is not ready |
| 8 | `0x4000` | a move to the closed end runs 200 steps past the calibrated closed position and finds no stall. The pin gives no resistance: the valve is not on a radiator, or the calibration does not fit the radiator |
| 9 | `0x4800` | a move to a position between the ends stops on a stall |
| 10 | `0x5000` | a move is requested while the motor has no reference position, or the target is above 3500 steps. The valve starts a calibration |
| 11 | `0x5800` | a move or a calibration returns a result that the state machine does not know |
| 12 | `0x6000` | move result 8. No code path that produces this result is found |
| 13 | `0x6800` | the voltage under motor load (tag `0273`) reads 2149 or less on two checks in sequence (@0x1d618). The valve then makes one last move and refuses the next ones |
| 14 | `0x7000` | a move to the closed end stalls more than 100 steps before the calibrated closed position |
| 15 | `0x7800` | a move reaches its target after the driver saw a load event |

A plant measurement agrees with code 8. A valve that is off its radiator reports
`01a3 = 0x4000`. After the valve is mounted it sends `d/*/mnt` and `01a3 = 0`.

The daemon names each state code and rates it. A warning keeps `fault` false: the valve
works, or it recovers with a new calibration, new batteries or a mount on a radiator.

| Code | Name | Rated as |
|---|---|---|
| 1 | `calibrationNoPinContact` | warning |
| 2 | `calibrationNoEndStop` | fault |
| 3 | `calibrationTravel` | fault |
| 4 | `shortTravel` | warning |
| 5, 7, 13 | `lowVoltage` | warning |
| 6 | `calibrationPower` | fault |
| 8 | `notMounted` | warning |
| 9 | `stall` | fault |
| 10 | `recalibrating` | warning |
| 11 | `unknownResult` | fault |
| 12, 15 | `state12`, `state15` | fault |
| 14 | `earlyStall` | fault |

Only code 8 is measured on a plant. The other names come from the firmware analysis
alone. Codes 6 and 7 also cover a motor driver that is not ready, which the names
`calibrationPower` and `lowVoltage` do not say. Codes 12 and 15 have no resolved cause,
so their names carry the number only. Codes 5 and 13 come only from the low voltage under
motor load, so the daemon also raises the low battery alert for them, and keeps it through the
code 7 of each refused move after them.

The wall thermostat sets the same bits `0x02`, `0x04`, `0x08`, `0x80` and `0x100000`
from the same conditions. Its two interface module records (0x5bd78, 0x5bd9c) hold no
status function, so the thermostat never writes `0fa3` and its state code stays 0. The
thermostat has no other fault word. A boiler fault travels in the `hvac/*` resources
and is not part of `01a3`.

`d/*/err` carries `01a3`, `1010`, `1011` to `1015` and `02a9`. The other tags hold
diagnostic values and have no confirmed meaning.

Calibration of the valve reports in `d/*/mnt`. Tag `01fa` (`calib_state`) is the
progress and tag `01fb` (`calib_error`) is the result code of the motor
(`valve_app_fsm_event`@0xab96, result from @0xeb38). The valve repeats a failed
calibration up to `0277` times (default 3) before it reports the failure. Errors 6 and
11 are not repeated.

| `01fa` | Meaning |
|---|---|
| 0 | idle, the valve waits for the mount signal (`01b8` = 1) |
| 1 | started |
| 2 | done, `01b5` and `01b6` hold the open and the closed position |
| 3 | failed, `01b5` and `01b6` read 0 except for error 6 |

| `01fb` | Meaning |
|---|---|
| 0 | no error |
| 1 | no contact with the valve pin |
| 2 | no end stop on the closing move |
| 3 | travel below 300 steps, or a stop in an early phase, or a move that an abort or low voltage ends |
| 6 | the voltage check refuses the start, or the motor driver is not ready |

Tag `0182` of `d/*/fallback` is the device fallback mode.

| Device | `0182` | Meaning |
|---|---|---|
| valve | 0 | the control of its zone is present (zone flag `6400` is not 0) |
| valve | 1 | the control of its zone is absent (`6400` = 0). The valve feeds its own temperature to the zone (`coap_zone_ctrl_attr_write`@0x30ad8) |
| thermostat | 0 to 3 | the mode of its fallback manager (@0x31664 refuses a value above 3). 0 is no fallback and 1 is the entry mode. `tado/fallback.go` names the modes |

A valve has no mode 2 or 3. A plant measurement shows `0182 = 1` on a valve directly
after pairing and 0 some minutes later.

The `z/s` control block names `6020` `zone_kind` (1 heating, 2 hot water) and
`6260` `zone_channel_enable`. The flags `6160` and `61e0` carry the home and away
state of the whole home: home reads `6160=1`, away reads `6160=2`. Flag `61e0`
reads 1 at home and 0 in away, except in a zone with an away temperature, which
reads 1 in away too. Flag `6180` reads 0 in every frame and keeps its tag suffix.

### Frame counter

The frame counter is an application field in the plaintext (`tado/frame.go`). It is
not part of the CCM nonce: the nonce is the first 13 header bytes. Tests on air show
that the devices accept lower counters, so there is no anti-replay enforcement. The
Router Advertisement takes the same counter as the unicast downlinks: in every
capture, a commercial broadcast carries the last unicast counter plus one. The
broadcast counter is not in the CCM nonce either (`BuildBroadcast`, nonce =
header[0:13]).

The daemon keeps the counter monotonic across restarts for its own bookkeeping. With
`--tx` on a live radio, it stores meta `tx_counter_resume` 4096 ahead of the counter
in use before the first frame. It moves that value on the tick once less than half is
left, and resumes from it on start. A stored `broadcast_counter_resume` is read as one
more floor and is not written. The `--txctr`/`--bcastctr` seeds stay as floors. A
dry-run or a replay reads them and stores nothing.

### Enhanced ACK FCS

The last 2 bytes of the 29-byte Enhanced ACK are the software MAC FCS over the 27
bytes before it (`macFCS`, CRC-16/CCITT reflected, init 0, little-endian). The CC1101
strips only the PHY CRC. Of 6978 distinct Enhanced ACKs in the capture logs, from the
coordinator and from every device, 6865 carry a valid FCS. The 113 others show bit
errors. `ParseEnhAck` refuses a bad FCS. An Enhanced ACK closes a downlink only when
it is addressed to us, because an overheard one carries a sequence number of another
node. The FCS is no authentication. So an Enhanced ACK updates the CSL phase and period
only of a node from the installation or of one that sent an authenticated Data frame.
It creates no node state for any other EUI.

### MAC retransmission

A device that misses our Enhanced ACK sends the frame again with the same MAC seq and
the same datagram under the next frame counter, 1.5 to 3.6 s later (app and pairing
captures). A CoAP retransmission is a new frame with a new seq. The commercial
coordinator does the same: a downlink that misses its Enhanced ACK goes out again
under the same seq and the next frame counter, 2 to 6 s later (long watch capture).
freedo retries a downlink that the Enhanced ACK delivers (`confirmBySeq`) under its
first seq. A downlink that waits for a CoAP answer (`requireCoAP`, fragmented, active
GET) retries as a new frame with a new seq.

Frame Pending (FCF `79ec`) says that another frame for the same device follows. The
commercial coordinator sets it on each fragment but the last. It sets it on a last or
single frame only while another frame for the device waits in its queue. freedo sets
it on the same frames: the queue of the device holds one more downlink behind the one
that freedo builds, or a CoAP reply finds a queued downlink.

freedo takes a frame as a MAC retransmission when it has the seq and the datagram of
the last frame from that source, inside 10 s (`tado/mac_duplicate.go`). Such a frame
gets the Enhanced ACK again, a CON gets the answer it was served, and nothing else runs
again. Other bytes under the same seq are a new frame. The 10 s bound covers a seq
restart after a reboot.

### CoAP message layer

- Message IDs. The commercial coordinator takes the MID of its own requests from one
  counter shared by every device. In the app capture, the MIDs advance from `0x0efc`
  to `0x608f`. freedo does the same (`nextMID`, random start in a process with no
  stored value). The daemon stores meta `coap_mid_resume` 4096 ahead of the last MID
  with the frame counters, and seeds `nextMID` from it on start (`SeedMID`). So a
  restart does not repeat a MID that a device still holds for deduplication. MID 0 is
  valid: freedo answers a CON with MID 0 and sends a request with MID 0.
  `CoAPReq.GenerateMID` asks for a new MID. `MID` is sent as given.
- Deduplication. freedo keeps the answer to each CON that it serves itself, per device
  and MID, for `EXCHANGE_LIFETIME` (247 s), at most 8 per device. A byte-identical
  retransmission gets the same answer and is not processed again. A MAC retry of the same
  frame (same seq) repeats the answer only when the copy it retries was answered, and it does not
  use the budget of re-acks. A CoAP retransmission (a new frame) is answered while the budget
  lasts: the budget is one answer and one re-ack that the device acknowledged with an Enhanced ACK
  on the Data frame. An answer in the radio queue counts until its completion, and leaves the
  count if the completion shows no ACK (a stale anchor, a lost frame). A re-ack never uses the
  train of one period once an answer counts. A CON whose answers the device never acknowledged is
  answered again with the train allowed, because the device still waits. A copy over the budget
  gets no answer, and neither do its MAC retries. A re-ack that ends with no ACK leaves the
  budget, so a device that keeps retransmitting gets re-acks on the anchor with no train, as many
  as its own CON retransmissions. The same MID with
  other bytes is a new request. Relayed and proxied exchanges and `time` are not
  cached. The active GETs and the proxied zone GETs are keyed by device and MID.
- MID spaces. An answer that a device addresses to us carries a MID of our counter, so
  it closes only a downlink that we authored (`confirmByMID`). A relayed ACK or RST
  carries a MID of the counter of its originator, so it closes only a queued zone relay
  (`confirmRelayByMID`).
- Reset. An empty RST that names the MID of our in-flight CON ends that exchange. The
  downlink is dropped with reason `coap-rst` and the log line `downlink-reset`, and the
  next queued downlink goes out. A retry under the same MID would read the same RST
  from the deduplication state of the device. A CON empty message (CoAP ping) addressed
  to us gets the empty RST of its MID.
- Options. The parser keeps every option value as opaque bytes, whatever its
  length. A relayed message goes out as its raw bytes. A Block2 longer than 3
  bytes is an error.
- Block2 reassembly. The daemon ignores a response block that repeats the latest block
  of an open transfer, as a MAC retransmission delivers it. A transfer lives 60 s after
  its latest block.
- Block2 serving. Block 0 fixes the document of the transfer per device and
  URI. The later blocks come from that document, with its ETag, until the last
  block or 247 s after the latest block. A block past 0 with no transfer gets
  an empty 5.03, so the device restarts at block 0.
- 6LoWPAN. The reassembler holds the raw fragments and parses CoAP once, over
  the whole datagram. A zone relay does not fragment: a hop over 127 bytes on
  air is refused with `zone-relay-too-large`.

### Router advertisement

The coordinator broadcasts an ICMPv6 Router Advertisement every 200 to 600 s: the
captured intervals run from 217 s to 592 s. This is the Contiki default of RFC 4861,
MaxRtrAdvInterval 600 s and MinRtrAdvInterval a third of it. A device that receives no
advertisement stops reporting after about 20 minutes. It then broadcasts ICMPv6 Router
Solicitations: a capture holds 180 solicitations from nine devices in 75 s. An
advertisement brings the devices back. They re-associate in four minutes.

This is the commercial answer to a solicitation, measured in the pairing capture. It is
the only capture of the commercial bridge that holds solicitations, all from the joining
valve.

- The bridge sends advertisements on the tick of a 1 s timer. In the eight captures, the
  wake-up trains start on one 1 s grid per capture. Three trains start 12 to 22 ms after
  a CSL exchange ends: the tick comes while the radio is busy. The answer train starts
  0.02 to 0.89 s after the solicitation. In one case, the train starts 22 ms after a
  `d/config` exchange.
- A solicitation less than 3 s after the last advertisement ended gets none, now or
  later (five cases, 0.4 to 2.8 s after). This is MIN_DELAY_BETWEEN_RAS of RFC 4861. The
  closest two trains start 4.0 s apart. A solicitation 4.2 s after gets its train.
- Some solicitations more than 3 s after get none, for a reason that the capture does not
  show (3.4 to 19 s after the last advertisement). A replay check explains some of them:
  the joiner counters sit below the counters that the bridge has already seen. It does
  not explain two of them. The sniffer RSSI does not separate the answered from the
  unanswered solicitations either: -88 and -87 dBm against -93, -80 and -80 dBm. One
  unanswered solicitation comes 255 ms after a Neighbor Solicitation.
- A solicited advertisement restarts the periodic interval. In the pairing capture, the
  last train that follows no visible solicitation comes 619 s before the capture ends. A
  periodic timer that kept running from it would send one more within 600 s. The four
  advertisements in that span each follow a solicitation within 0.9 s, and none comes in
  the last 308 s.

The advertisement carries option 25 with the IPv4 netmask 255.255.255.255, a gateway and a
DNS address. The two addresses travel as IPv4-mapped IPv6 addresses. The commercial bridge
advertises the gateway and the DNS address of its LAN. freedo sends `options.router_gateway`
and `options.router_dns`, and `0.0.0.0` while they are unset. This is not verified on a
device.

freedo answers a solicitation with one burst at once, and with none when the last burst
ended less than 3 s before. The advertisement is a broadcast, so the burst on air answers
every device that asked. freedo also answers the solicitations that the commercial bridge
leaves unanswered for no visible reason, because a device without an advertisement stops
reporting. The periodic beacon draws each interval between a third of
`--beacon`/`beacon_sec` and all of it, 200 to 600 s by default. An answer to a
solicitation starts a new interval. Both the beacon and the answer need an armed
transmitter. A dry-run logs the solicitation instead.

### Link layer, planes and report timing

These facts come from a long passive recording of a commercial coordinator at work (the
heat-demand capture).

MAC layer:

- Only the coordinator sends wake-up trains. No train targets the bridge, because the
  coordinator receiver stays on. A device sends its uplink without a train. A train
  carries the sequence number and the short destination of the Data frame that follows.
  The Data frame starts 9 to 24 ms after the last wake-up frame (median 12 ms).
- A train has one of two shapes: rendezvous 248 to 0 in 21 frames over 79 ms, or rendezvous
  3125 to 0 in 254 frames over 1.003 s. The frame step is 12.5 rendezvous units, which is
  4.0 ms. A broadcast (`0x49e8`) goes behind a full 3125-unit train to `ffff`.
- An Enhanced ACK follows a Data frame 5.0 to 8.0 ms after it (median 6.0 ms).
- A retransmission keeps the MAC sequence number and increments the application counter. The
  gap is exactly 2.0 s or 3.0 s, with up to three attempts.
- The application counter increments once per transmitted frame and per source, with no reuse.
- Frame Pending (`0x79ec`) means that more frames are queued on the same link, not that the
  frame is fragmented. Every frame with it was followed by another frame within 5 s. For plain
  `0x69ec` frames this was true in 43 % of the cases.

Addressing planes:

| Plane | Query form | 6LoWPAN | Use |
|---|---|---|---|
| device | `?id=N`, or none | link local, both interface ids from L2 | the bridge commands a device |
| home | `h/<home>/...` | link local | a device reports to the bridge and the cloud |
| zone | `?lid=N` | context 0 | a device talks to a device, the bridge relays at L2 |

The bridge relay adds exactly 1 byte to the frame: the in-line hop limit, because the relayed
datagram can no longer compress 63 into the IPHC HLIM field. The relay latency is 0.15 to
2.7 s, which the 1 s CSL period bounds.

freedo also sends a relay at once, on the sample anchor that the bridge holds for the target, and
never with a train of one period. When the bridge has no anchor, or 4 tries get no Enhanced ACK,
the relay stays queued and goes out at the next exchange with the target, where a train is
allowed. A copy that the sender retransmits starts the immediate attempts of a waiting relay
again. A relay behind another downlink of the target goes out when that one ends. A copy that
freedo fans out to the other members of a zone follows the same rules (the daemon has the fan-out
off). On a plant with an RU02 and two valves, both valves took a new setpoint 12 to 36 s after the
write to the RU02 (two writes of 2026-12-30), and 1:42 to 7:04 min after it when the relays waited
(two writes of 2026-12-29). The fan-out is tested with synthetic frames only
(`TestZoneFanOutDispatchedAtOnce`).

Heat demand chain, detail:

- A valve publishes `40a0` on two paths. One is `PUT h/<home>/z/N/act` with `40a0` alone.
  The other is a `2.05` message of 75 bytes with `4060` (zone temperature), `40a0` and
  `0135` (humidity): the `z/p` observe notification of the owner. The bridge relays that
  message to the wall thermostat as 76 bytes.
  Every zone device does this.
- The wall thermostat publishes `PUT h/<home>/c/N/act` with `4040`, `4000`, `4080` (circuit
  demand) and `2090` (heat active). `4000` and `4040` are the target and the temperature of the
  circuit lead zone (`LeadZoneTargetC` and `LeadZoneTempC` in the API).
- Timing after a setpoint write that raises demand: the valve answers `2.05` with `40a0=100`
  after 1.25 s and the relay reaches the thermostat at 2.2 s. The thermostat sends `z/cpe`
  with `4160=100` at 3.3 s, `c/N/act` with `4080=100` at 4.2 s, `z/N/act` with `40a0=100` at
  12 s, `c/N/act` with `2090=1` at 16 s, `hvac/mon` with `0450=40.00 C` at 41 s, and
  `0452=53` with `0457=1` (burner on) at 45 s.
- Timing after demand falls to 0: `z/cpe` with `4160=0` at 5.8 s, `c/N/act` with `4080=0` at
  8.4 s, `z/N/act` with `40a0=0` at 22 s, `hvac/mon` with `0450=0.00 C` at 51 s, `2090=0` at
  52 s and `0452=0`, `0457=0` at 60 s. Demand at 100 % lasted 205 s, `2090` stayed 1 for
  44 s after the demand reached 0, and the burner ran 219 s.
- The fan-out of `z/cpe` to six zones takes 41 s on the rising transition and 50 s on the
  falling one. The thermostat sends one `z/cpe` per zone and the bridge relays it to each
  device of that zone.

Boiler link: `hvac/mon` frames carry only changed attributes. `0450` is the control
setpoint and ramps (40, 46, 48 C), then falls to 0 when the burn ends. `044c` reads
39.10 C and then 46.40 C during the burn. `0458` is the flame current (OT36), in 0.1 uA on
the wire, and it changes in most frames. The meaning of `044c` is not resolved. `2040` never appears in these frames.

Write bodies (decrypted, byte-exact). The home was in the state `6160=2` at capture. Tag
`6200` is absent in both:

```text
manual overlay, 38 bytes:
61600102 61800100 60200101 61e00100 62400102 62600101 62800209c4 62e00100 6440020001
return to schedule, 29 bytes:
61600102 61800100 60200101 61e00100 62400100 62e00100 6440020001
```

The two downlinks carry tokens of different lengths (2 and 8 bytes), which explains why the
frame is 3 bytes shorter and the body 9 bytes shorter.

The zone-plane echo of a block (`PUT z/s?lid=N`) uses another tag order, with no `6440`:
`6280 6240 6260 61e0 6160 6180 6020 62e0`. After a return to schedule the valve still reports
the last `6280` together with `6240=0`. The applied schedule setpoint appears about 5 s later
in `c/N/act` tag `4000`.

After a `PUT d/config`, the valve repeats one sequence:

- `2.04` and `GET d/<serial>/config` after 1.8 s.
- The `2.05` answer after 3.0 s.
- A zone push to the thermostat after 4.1 s.
- Five GETs of `h/<home>/z/N/config` with fragmented answers from 4.2 s.
- Then, within 22 s: `PUT z/p?lid=N`, `d/<serial>/sen`, `d/<serial>/act`,
  `h/<home>/z/N/act`, `d/<serial>/err` and `d/<serial>/fallback`.

The `2.05` answer to the device read carries the nine first tags of the document and
omits `015a`. The offset in `0140` is the difference of `012d` and `012e`. A residual of
0.01 to 0.03 C comes from rounding, because the device applies the offset to a value with
more resolution than `012e` reports.

Open questions on tags:

- `z/p?lid=N` carries `0135` with a value that differs from the `0135` of `d/<serial>/sen` for
  the same device (62.70 % constant over 594 s against 64.20 to 64.80 %). `4060` in the same
  payload matches `012d` exactly.
- `0265` and `0294` pair with the valve travel. The data do not separate an absolute position
  from the length of the last movement.

### Firmware state and transfer

The `d/fw/state` document holds the device type (`01a0`), the running internal slot
(`003a`/`003b`), the external slots 0x10 (`0035`/`0036`) and 0x11 (`0039`/`003c`), the
build hash (`0210`) and `0285`. A version is `major<<6 | minor`. The status nibble holds
four bits: bit 0 pending, bit 1 image, bit 2 active, bit 3 confirmed. Valves and the wall
thermostat both report type 8, so the type does not tell the hardware.

The coordinator sends `POST d/fw` with Block1 and blocks of 128 bytes, one block at a
time. Block 0 opens with a 20-byte header: `01a8` size (4 bytes, without length bytes),
`01a9` unused, `01aa` CRC16, `01ab` version. The CRC is CRC-16/CCITT-FALSE over the whole
slot window of 0x73000 bytes, padded with 0xFF. The image is the application linked at
0xa000. The device refuses to start a transfer when its running image is not confirmed.
The bootloader activates a pending image only with a version equal to or above the running
one. The device confirms the new image at the first `2.xx` answer to its
`PUT d/<serial>/fw/state`. Nothing on the device checks that an image is for its hardware.

A device can also ask for an image. The valve registers the receiver `d/fw/rq`. A payload that
starts with tag `01db`, one length byte and a version as text (`215.1`) arms a request. The
device keeps 9 characters. A payload of less than 4 bytes or a length above 10 gets `4.00`.
Another first tag arms nothing. With the request armed, the device sends a confirmable
`POST d/<serial>/fw/request?version=<text>` (`coap_fw_rq_build_msg`@0x20ec0, receiver handler
@0x20e18, valve 215.1). The commercial bridge sends the order as `PUT d/fw/rq` to the device on
port 5683, with the version as `major.minor` (bridge image, @0x424a4). The Block1 handler of
`d/fw` does not read the armed request, so a transfer needs no order before it. freedo sends no
order: it starts the transfer itself. The order and the request come from the firmware read
only. No capture holds them.

No transfer has run on air. The tests use synthetic data only.

### Wireless temperature sensor

Its serial prefix is `SU` (`KindSensor`, `"sensor"` in the API). `tado/serial_learn.go` and
`reSerial` in `tado/tlv.go` accept `VA`, `RU` and `SU`. This section records what the sensor
does on air.

Sources. The sensor trace is a decoded and redacted recording of one sensor on a third-party
coordinator (2026-11-17 and 18, attached to issue #7). Its identifiers are invented. The notes
[docs/SENSOR.md](https://github.com/svenrienstra/tado-local-coordinator/blob/master/docs/SENSOR.md)
of the same author (tado-local-coordinator, MIT) add facts that the trace does not hold. A fact
marked "reported by SENSOR.md, not seen in the trace" rests on those notes alone. The coordinator
of the trace is not the commercial bridge. Its answers are its own, so the trace shows what the
sensor accepts, not what the commercial bridge serves. The trace holds no valve and no wall
thermostat.

What it is:

- It is a battery device with no motor, so a changed document homes nothing. It reports the
  battery voltage in `d/<serial>/sen` tag `0162` (4153 to 4198 mV in the trace).
- `d/fw/state` reports type `01a0`=8, the type of the valves and the wall thermostat. The
  running slot is `003a`=`35c1` (215.1), slot 0x10 is `0035`=`1241` (73.1), slot 0x11 is
  `0039`=`35c1` (215.1) and `0210` is the build hash. The document also holds `0180`=1 and,
  in 5 of 6 frames, `014c`=1. It has no `0285`. The 6 frames of the trace come at the join
  and the re-join of 2026-11-17, not on a timer.
- After its first config it sends `d/<serial>/err` (`01a3`=0) and `d/<serial>/fallback`
  (`0182`=0), as a valve does. The trace holds no `d/<serial>/act`.

Join:

- A device that holds the key of another network must be factory reset on the device. In the
  trace header, a pairing reset did not make it leave the tado network. SENSOR.md adds that a
  long press and the pairing-reset menu entry left the old key in place and the device showed
  E0, and that the commercial bridge must be unplugged, or it answers the Beacon Request.
  Reported by SENSOR.md, not seen in the trace.
- The sequence of the trace: a Beacon Request, answered. A Router Solicitation under the pairing
  key. Two Router Advertisements. `POST d/pair` with tag `12` (the key in plaintext). An ICMPv6
  Echo Request. The `2.04` for `d/pair`, 2.1 s after the POST. Then `POST auth/token`,
  `PUT d/<serial>/fw/state`, `GET time`, `PUT z/p?lid=11` and `GET d/<serial>/config`.
- `auth/token` carries `0260` (the serial as a string) and `0007` (16 bytes under the cloud
  key of the device). The answer is `2.05` with `025e` (the session id) and `025f`=`05a0`
  (1440, meaning unknown).
- The answer to `GET time` is `2.05` with 5 bytes and no option: the byte `0d`, then the Unix
  time as 4 bytes, little-endian. The value matches the time of the host link to the second.
- After a host restart the sensor re-associates with a Router Solicitation and an Echo Request,
  then reads `d/<serial>/config`, with no new `d/pair`. After an action on the device that the
  trace does not name (2026-11-17, 11:04), it sent Router Solicitations under the pairing key
  again. Four `d/pair` POSTs 7 s apart got no answer, twice. From 11:41 it reported under the
  network key again.
- With no Router Advertisement, the last uplink came 29 minutes after the last advertisement
  (09:50 to 10:19). Router Solicitations every 3 s began 8 minutes after that uplink. The trace
  has gaps, so it does not pin the 20 minutes of [Router advertisement](#router-advertisement).
  The sensor samples the channel every second and sends right after a sample, so an anchored
  reply lands about 1 s later. Reported by SENSOR.md, not seen in the trace.

Config and zone documents. The sensor sends every GET with Content-Format 42 and Block2
`NUM/0/128`. The host answered with ETag and Block2 and no Content-Format. Values are big-endian.

| Path | Tags the sensor accepted | Notes |
|---|---|---|
| `GET d/<serial>/config` | `0143`=0, `015c` home id (u32), `02b3`=0, `015e`=`0d0b`, `0158`=`0200` | 25 bytes. Shorter than the thermostat document: no `0140`, `015d`, `0149`, `021a` or `015a` |
| `GET h/<home>/z/11/config` | `6020`=1, `63e0`=1, `63a0`, `8000`, `8400`, `6040`, `6080`=1000, `60a0`=500, `60c0`=1500, `60e0`=1, `62c0`=900, `6380`=900 | 217 bytes. The document of [Zone config document](#zone-config-document), with the sensor as owner and only member |
| `GET h/<home>/z/11/s` | `6160`=1, `6180`=0, `6020`=1, `61e0`=1, `6200`=1800, `6240`=0, `62e0`=0 | 29 bytes. The block of [Zone read path](#zone-read-path), with no `6440` |

- `015e`=`0d0b` is the role byte `0d` of the elected owner and the zone id 11, as in
  [Heat demand chain](#heat-demand-chain). The sensor takes the document without `015d`, the
  interface module id. SENSOR.md warns that a wrong `015d` harms valves and thermostats and that
  the id for a sensor is unknown. Reported by SENSOR.md, not seen in the trace.
- Every URI of the zone document is `coap://[fe80:0:0:0:<EUI-64, U/L bit flipped>]/z/<r>` and
  names the sensor itself. `63a0` and `8000` end in `/z/s`, `8400` and `6040` in `/z/p`. The
  trace holds no `/z<N>` form of `6040`, no `8200` and no `6060`.
- The first reads came in this order: `d/<serial>/config` twice with two MIDs about 3 s apart,
  the zone document in 4 blocks, `PUT d/err`, `PUT d/fallback`, and the zone state 6 s after
  the last block. Then it sent `d/<serial>/sen`, `PUT h/<home>/z/11/act` with `40a0` alone and
  `PUT z/s?lid=11`, the echo of its zone state.
- Later, it reads `d/<serial>/config` and the zone document about hourly, with the held ETag,
  and takes `2.03` (7 pairs in the trace). It reads the zone state every 20 minutes and about
  5 s after each config pair.
- Before the host serves a `d/config`, the sensor repeats the GET under one MID up to 20 times
  over 3 to 4 minutes, then starts a new MID. In the same period it sends one `z/p` PUT up to
  20 times under one MID, although the host ACKs every copy with `2.04`. After the zone
  document is served, most `z/p` updates go out once. The cause is unknown.
- `z/p?lid=11` carries `4060` (temperature, centi-degrees), `40a0` (demand, %) and `0135`
  (humidity, 0.1 %), with Max-Age 1800, to port 5683. `d/<serial>/sen`, `act` and the
  documents go to port 4005. `d/<serial>/sen` carries `0162` (battery, mV), `012d` and `012e`
  (temperature, centi-degrees), `0135` and `0136` (4 to 6, like the ambient light tag of the
  valve, not proven for the sensor). `012d` equals `4060` of the same moment. `012d` minus
  `012e` runs from -0.22 to +0.05 C while no `0140` is served.
- The host answered `2.04` with no body to every PUT of the sensor, and the sensor accepted it.
- Paths seen in SENSOR.md only. `PUT d/identify` gets `2.04` and the display shows "HI".
  `GET d/fw/state` gets `2.05`. `GET z/config` and `GET z/config?lid=11` get an empty `2.05`.
  `GET z/s?lid=11` gets `6160`=1, `6020`=1, `61e0`=1, `6200`=1800, `6240`=2, which is probably the
  state after a reset. `GET d/config`, `d/fw` and `d/sched` get `4.05`. `GET d/lock` gets `4.04`.
  `GET z/s` with no query gets `4.00`. A wrong document is repaired with a new ETag or with
  `POST d/reboot`. Reported by SENSOR.md, not seen in the trace.

Block2. A document with more than one block goes out in 64-byte blocks:

- The sensor sends every block request with SZX 3 (128 bytes). The host answered with SZX 2 and
  counted `NUM` in its own blocks. The 217-byte zone document came as `0/1/64`, `1/1/64`,
  `2/1/64` and `3/0/64` (64, 64, 64 and 25 bytes). The sensor asked `1/0/128`, `2/0/128` and
  `3/0/128` in turn and stopped at the last block.
- A host that read `NUM` as RFC 7959 section 2.4 does (block 1 of 128 is block 2 of 64)
  answered `NUM` 1 with its block 2. The sensor asked `NUM` 1 again several times, restarted at
  `NUM` 0 every few seconds and never finished (2026-11-18, 09:27 to 09:29). Serving `NUM` as
  asked ended the loop.
- The trace holds no 128-byte answer. SENSOR.md gives the reason for 64 bytes: each block then
  fits one frame. Reported by SENSOR.md, not seen in the trace. freedo serves 64-byte blocks
  (`SZX 2`, `NUM` counted in 64-byte blocks) to a sensor when it requests `SZX 3` (128), which
  matches the 217-byte zone document on air (`0/1/64` to `3/0/64`).
- The `2.03` of a conditional GET carries Block2 `0/0/64` in the trace. The sensor accepted it.

Zone controller. The zone document names the sensor as owner and as measuring device. The sensor
then runs the controller of the zone, like a valve:

- It computes `40a0` from the setpoint it holds and its own temperature. At 18.00 C set and
  18.66 C measured, it reported 0 %. At 20.00 C set and 17.91 C measured, it reported 100 %. It
  reports the value in `PUT h/<home>/z/11/act` and `PUT z/p?lid=11` 1 to 4 s after a change of
  its zone state.
- A write of `z/s?id=11` with a new `6200` reaches the sensor: the echo shows the new value
  (21.00 C at 15:08, 18.00 C at 15:11). The trace holds the echo, not the write. The write body
  (`6160 6180 6020 61e0 6200 6240 62e0 6440`) and the setpoint on the display are reported by
  SENSOR.md, not seen in the trace.
- The echo has the order `6240 6200 61e0 6160 6180 6020 62e0`, or `6280 6240 6260 6200 61e0 6160
  6180 6020 62e0` with an overlay.

Overlay. A setpoint set on the sensor is a device overlay, as for the wheel of a valve (see
[Setpoint write path](#setpoint-write-path)):

- The sensor sends `CON PUT h/<home>/z/11/overlay` with `6280` (the setpoint), `6240`=2 and
  `6260`=1. Its demand follows within 1 s (`act` 94 % at 21.00 C, 100 % at 20.00 C). The echo
  `z/s?lid=11` follows 3.1 to 4.7 s after the PUT.
- The sensor reads the zone state about every 20 minutes. When the host answers with `6240`=0
  and no overlay tags, the sensor drops the overlay at once. In the trace, 17 minutes after a
  21.00 C overlay, the demand fell from 100 % to 53 % within 4 s and the echo read `6240`=0.
  The echo still held `6280`=2100 and `6260`=1, because the sensor keeps every tag that the
  body omits.
- A setpoint set on the device therefore lasts at most about 20 minutes, unless the coordinator
  keeps the overlay and serves it in the zone state (`6240`, `6260`, `6280`) until it ends.
- The host of the trace kept a 20.00 C overlay for 5 minutes: the PUT came at 19:16:51 and the
  expiry write at 19:21:51. No zone state read falls between them, so the served overlay state
  and the loss of the overlay at a host restart are reported by SENSOR.md, not seen in the
  trace.
- The expiry write is `CON PUT z/s?id=11` from port 4005 with Uri-Port `ffff` and Content-Format
  42. It carries `6160 6180 6020 61e0 6200 6240 62e0` with `6240`=0 and no `6440`. The sensor
  answered `2.04` after 1.1 s. The demand fell from 100 % to 36 % within 4 s and the echo came 6
  s after the write. This is the expiry write of [Setpoint write path](#setpoint-write-path).

On-air checks on `SU02` against freedo (beyond the trace above):

- Omitting `0149`, `015d` and `021a` returns those tags to their default on the device (in the
  valve and thermostat firmware, each `d/config` `2.05` resets the config store before writing
  the tags of its body). freedo's document also carries `02b2` (UTC offset), which the trace
  document did not.
- An empty `PUT d/config` re-read trigger is answered with `2.04`, and about 1 s later the sensor
  fetches `GET d/<serial>/config` and `GET h/<home>/z/N/config` and applies an updated `0140`
  calibration offset.
- Offline weekly schedules work on the sensor: it fetches `GET h/<home>/z/N/sched` (`2.03` when
  empty), accepts `POST d/<serial>/sched` (`2.05`; in the shared valve and thermostat firmware,
  `PUT` answers `4.05`), and fetches the full `h/<home>/z/N/sched` (`2.05`) once configured.
- `PUT h/<home>/z/N/overlay` is answered `2.05`, and `PUT z/s?id=N` (`2.04`) applies half-degree
  setpoints (e.g. `11.5 °C`; the LED matrix rounds `.5` up on display while holding `11.5 °C`).

## Firmware bridge v2

Architecture and build: [`firmware/cc1101_bridge/README.md`](../firmware/cc1101_bridge/README.md).

Hardware validation:

- Passive RX: 1027 CRC-OK frames in 4 min, with 20 frames of 64..113 bytes intact.
- Live coordinator session: 8 warm CSL transmissions, every one `sent=22` (bound 3..25),
  zero TXFAIL and zero missing-anchor errors. The setpoint and return-to-schedule downlinks
  arrived with matching CoAP mid and token.

`Bridge.Send` (Go): with `MCSM1=0x3F` (TXOFF=RX), the chip never returns to IDLE. So TX
completion is "MARCSTATE out of 0x13/0x14 and `TXBYTES&0x7F == 0`", polled at 1 ms.

Idle drain: frames that the bridge catches between transactions get the Enhanced ACK and
go to the CSL inbound ring, while the bridge knows a coordinator. The daemon polls CSLQUEUE
before every receive window, so a stored frame reaches the emulator within one window. This
is validated on air with firmware v2.3: no CSL queue poll stall in an 80 minute live
session. A double ACK on air is not measurable without a second receiver.

Serial resync (`cc1101/bridge.go`): a reply carries no command echo, and the firmware
answers every request once and in request order. Each request checks the shape of its
reply. A reply of the wrong shape is the late reply of an earlier request, so the request
reads past it, at most 2 times, to its own reply. A request that misses its deadline leaves
its reply owed. The next request first sends a PING. It reads every reply before the
`CC1101BRIDGE` banner as an owed reply, in request order. A late poll reply goes to a queue
that the next polls return first, so no completion and no auto-ACKed uplink is lost. A
drain that stays busy for 3 s is an error.

Bridge reboot: an ESP32 reset (watchdog, brownout) with the USB link up leaves the CC1101
on reset values, IOCFG0 `0x2F`. Every request still gets an answer, with empty polls and
empty receive windows. The live owner reads IOCFG0 back after a lost CSL completion, and
after 40 receive windows (about 10 s) with no CRC-OK frame. Any value but `0x07` ends the
owner. The daemon then exits 1, so its supervisor restarts it and configures the chip.
`Configure` flushes the CSL queue before the reset.

Firmware v2.5: `CMD_RESET` clears the CSL queue, its completions and its
inbound ring. `CMD_RECV` and `CMD_AUTOACK` leave the radio in RX, so the idle
drain answers an uplink between two host windows. A full inbound ring gets no
Enhanced ACK.

Firmware v2.8 follows the CSL transmitter of the commercial coordinator
(`csl_tx_statemachine` at 0x36948, `csl_compute_rendezvous` at 0x47574 and
`csl_enhack_build_send` at 0x367b8 of `tado_stm32f411.bin`, timer ticks of
32 us), except for the listen before transmit, the drift estimate and the
Enhanced ACK phase.

- Listen before transmit: left out, because it broke delivery on air. The commercial
  coordinator waits a random 0 to 6 x 20 ticks, listens 124 ticks and gives up with a
  collision status when a packet is on the air. On-air bisection, 15 min per build, same
  host code, same plant: v2.5 plus that listen alone (3.97 to 7.81 ms, ending where the
  train starts, BUSY `0x1b` on a packet) got CSL ACK 43.9%, against 81.7% for v2.5 and
  79.6% for v2.5 plus the anchor changes below. Jobs without the bootstrap flag: 33/102
  against 78/100 and 49/61. Jobs with it: 35/53 against 65/75 and 41/52. One job ended BUSY.
  The 1 s train kept its rate (27/33 against 22/25). The anchored 80 ms train lost it
  (41/109 against 121/147), also right after a refresh: an anchored job within 1 s of an
  answered anchored job got 6/17 against 50/52. 23 of 33 unanswered anchored CoAP ACKs came
  back as device retransmissions, against 3 of 12 with v2.5, so the devices did not take the
  Data frame. The root cause is open. The host keeps `cc1101.ErrCSLTxBusy` for status
  `0x1b`, which v2.8 never sends.
- Anchor life. The commercial coordinator keeps a neighbour until 4 missed
  Enhanced ACKs. The bridge has no age limit and keeps the anchor until 4
  misses in a row. An ACK window of an anchored train that ends with a bad-CRC frame of length
  byte 29, the length of an Enhanced ACK, is not a miss: the device builds the ACK in a fixed
  layout, so it sampled the channel at the predicted instant and the frame arrived damaged. The
  job still ends with `0x17`. A train with no anchor timing (a bootstrap job over an anchor that
  has missed, or a new neighbour) covers a whole period and shows nothing about the anchor: the
  miss counts.
- Periodic broadcasts of other devices. A device that lost its coordinator broadcasts a Router
  Solicitation every 3.000 s (52 bytes, about 10 ms on air, sent 0 to 4 ms after its tick by its own
  listen). The period is a multiple of the CSL period, so the phase against a device that samples once
  a second moves only with the clock drift. The solicitation then falls into the gap between the wake-up
  train and the Data frame of the same sample, every third second for hours. Measured on an SX1276
  board on 2026-12-17 with six such devices of a switched off commercial bridge (-49 to -63 dBm) and one
  valve at -47 dBm. The bridge learns the period of each sender from its frames and takes the next
  sample when a broadcast is due, at most two samples later.
- Dead zone. A device misses an anchored train about half of the time when its sample falls in a zone
  of about 700 us of the wake frame step, although the train covers the sample. Measured on a plant
  with 9 devices from the `csl tx` lines (13 h on 2026-12-28 and 2 days from 2026-12-05), first
  attempts on an anchor 25 to 250 s old, with the zone and the drift of each device fitted on half of
  them: on the other half, 41 % and 38 % lost in the zone, 3 % and 2 % outside. The zone is 1700 to
  2400 us after a multiple of the step (4005 us on the CC1101), counted from the start instant of the
  train. An independent bridge firmware found the same zone with an SDR, 1250 to 1950 us after the
  preamble of a wake frame ([tado-bridge-firmware](https://github.com/aavdiere/tado-bridge-firmware)).
  The bridge starts the train up to one step earlier to keep the predicted sample out of the zone.
- Drift. The bridge estimates it for the phase of the train only, and the window follows the nominal
  period of 1 s. The commercial rule
  (two samples at least 60 periods apart, error above 480 us per period discarded) divides
  the error of samples that are stamped to 32 us. The bridge stamps a sample on the GDO0 edge
  of the Enhanced ACK. A host simulation (refresh intervals of the commercial captures, 90 s
  refreshes, 30% of stamps up to 20 ms late) gives 92% of anchored trains on the sample with
  the estimate and 100% without it. The device clocks run within -6 to +18 ppm of the capture
  host over 15 h of long watch captures, each on one continuous grid of 1 s. The guard covers
  this without an estimate.
- Guard. The commercial train is a fixed 79.4 ms around the sample. The bridge
  starts at the same 40 ms on each side and adds 30 ppm of the time since the
  last refresh, up to half a period, where the train covers the whole period
  as the bootstrap train does.
- ACK stamp. A refresh takes the GDO0 stamp only when it is later than the Data
  frame, else the instant the ACK is read. An earlier edge belongs to another
  frame and puts the anchor up to one period off.
- Enhanced ACK phase. The bridge sends the phase of the host request, as v2.5 does, and keeps
  the last one known for a CSLTX without the follow flag. The commercial phase is free
  running: the timer in units of 320 us, truncated to 16 bits. In both capture sets, the phase
  minus the capture time in those units stays constant within 10 units. The valve stores the
  phase as the coordinator anchor, `rx - phase x 10` ticks, with the same drift rule and
  4-miss eviction (`csl_nbr_period_update@0x2fed4`, from `csl_transmit_frame@0x15f94`).
  `mac_periodic_next_wake@0x2fe00` projects that anchor to the next coordinator sample.
  `csl_tx_sample_offset_get@0x2ffd0` defers an uplink past 15.6 ms (488 ticks), and
  `csl_tx_wait_sample_window@0x2ffe8` busy-waits for a closer one. The static reading found no
  read of that entry in the own sample schedule of the valve (`csl_period_timer_update@0x15878`,
  `csl_sched_restart@0x158e8`). Device uplinks in the commercial captures fall uniformly over
  the advertised grid, so the deferral is not seen on air. Open: whether a phase that jumps
  between ACKs moves valve uplinks onto the valve's own sample.
- On air, v2.6 (drift estimate, free-running phase, a listen that pushed a close sample one
  period later) against v2.5, in the first 15 minutes after a restart: CSL ACK 45.7% (122/267)
  against 75.2% (179/238), and 21 against 8 "no target sample anchor". Anchored jobs of v2.6:
  71 ACK, 95 sent with no ACK, 25 busy (`sent=0`). So 43% of the anchored trains on air got an
  ACK, against 77% (112/146) with v2.5. The trains went out and were not answered. The
  simulation does not reproduce the drop with any stamp error below 20 ms. v2.6 also listened
  before the train, and the listen alone gives the same drop. So this run does not tell whether
  the free-running phase is harmful. The bridge keeps the host phase.

Firmware v2.9 adds the pair window (`CMD_PAIRWIN`, see Pairing). It also takes a Frame
Pending advertisement (`59e8`) in `CMD_RABURST`. The beacon answer runs only in the idle
drain and in `CMD_AUTOACK`, never in the CSL state machine, and only while the host keeps a
window open.

A host harness compiled from the sketch lines answers the three captured requests with the
captured beacons byte for byte. Compare a v2.8 build with the same toolchain. Every function
of the CSL and Enhanced ACK paths compiles to the same instructions (`spiXfer`, `ccSendFrame`,
`rxPump`, `ccAutoAck`, `cslStart`, `cslSendWake`, `cslSendData`, `anchorNextSample`,
`cslDrainWindow`, `cslStoreInbound`, `cslDeliver`, `rxWaitFrame`). Only literal and call
addresses move. `radioTask` inlines the idle drain and the CSL steps. It makes the same calls
plus the `pairAnswer` call of the drain, with one block placed elsewhere. The beacon code has
its own copy of the MAC FCS and reads the GDO0 stamp itself. A build that shared `macFCS` lost
the constant length 27 in the ACK code and gained a `memw` barrier in `spiXfer`.

Link-maintenance echo. The commercial coordinator sends the ICMPv6 echo to a device that it
holds no sample for behind a train of one period (253 wake frames, first rendezvous 3125, in
a long watch capture). It sends the echo to a synced device behind the short train. freedo
sends the echo with `CSLBootstrapAlways`: the bridge uses the anchor when it has one with no
miss, else the train of one period. The echo does not end as "no target sample anchor".

### Bad-CRC frame records

A frame with a bad PHY CRC in the ACK window or the follow window of a queued job leaves no
trace in the reply, except that the follow reply counts in `dropped` the bad frames of the
follow window and the good frames that find no slot. With `CMD_BADFRAMES` (`0x12`, 1 byte, the
level, echoed) on, the bridge keeps a record of the first 4 bad frames of each window, so a lost
Enhanced ACK or a lost answer shows what arrived instead. The switch is off after boot and
after `CMD_RESET`. The daemon sends it in `Configure`, before the airtime load, only with
`--radio-diagnostics`. Level 2 gives the record of type `03` with the header of the frame, and
level 1 the record of type `02` with 3 bytes. The daemon asks for level 2 first. A bridge from
before level 2 answers `0xE3` to the byte 2, and the daemon asks again with 1. A bridge that
predates the command answers `0xE0`, and the daemon runs without records.

The bridge flushes a frame whose length byte is 0 or above 140 while it assembles it: it makes no
record and no count. A length byte of 1 or 2 gives a type `02` head that the bridge pads with
zero bytes, and a type `03` record with `n` of 1 or 2.
The length byte is the one received, so a bit error can change it.

A `CSLQUEUE` poll sends one record per reply, before the completion of its job. The reply starts
with the type byte `02` at level 1 or `03` at level 2 (a completion is `00`, an inbound frame `01`):

| bytes | field |
|---|---|
| 0 | type `02` or `03` |
| 1-2 | job id, big endian |
| 3 | window: 0 ACK window, 1 follow window |
| 4 | length byte of the frame as received |
| 5 | type `03` only: `n`, the number of head bytes, 0 to 23 |
| next 3 (type `02`) or `n` (type `03`) | the bytes after the length byte |
| next | RSSI register byte (`cc1101.rssiDBm` converts it) |
| next | LQI, CRC bit clear |
| next | FREQEST |

The type `02` record is 11 bytes. The type `03` record is `9 + n` bytes. The head of a type `03`
record is the first 23 bytes after the length byte, or the whole frame when it is shorter. 23
bytes hold the longest 802.15.4 header (frame control 2, sequence number 1, 2 PAN IDs of 2 and 2
extended addresses of 8). The firmware copies the bytes and does not read the frame control, so
it works the same on a header that a bit error damaged. The host parses each type with its exact
length and refuses any other record.

The host reads the head as an IEEE 802.15.4-2015 header (section 7.2.1). The frame control picks the
fields. The sequence number is absent when the version is 2 and bit 8 is set. The destination and
source addresses are 2 bytes (mode 2), 8 bytes (mode 3) or absent (mode 0), and mode 1 is reserved.
The PAN IDs follow table 7-2 for version 2 and the intra-PAN rule for versions 0 and 1. A data frame
`79ec` has extended addresses and PAN ID compression, so it has no PAN ID:
`FCF(2) seq(1) dst(8) src(8)`, 19 bytes. The Enhanced ACK `42ee` has the same layout. The frame
control types 4 to 7 (reserved, multipurpose, fragment, extended) have another layout, and their
addresses read as unknown. A secured frame (FCF bit 3) is encrypted from offset 16 (`tado.Frame`).
The source of a Data frame starts at offset 11, so its last 3 bytes are encrypted. The host prints
the 5 bytes from the frame and the 3 bytes that every node shares, as `Frame.SrcEUI` does, so a node
has one `src` value. Any other address of a secured frame that reaches offset 16 reads as unknown.

The daemon logs one line per record, with the node of the job. A type `03` record adds the sequence
number and the addresses, in the spelling that the daemon prints at start (an EUI as the 16 hex
digits of its air order, a short address as 4 hex digits), and the node when the address is the job
target or the bridge, compared on all 8 bytes of the EUI:
`csl ack node=<node>: dropped CRC-failed frame len=29 seq=17 src=<eui> src_node=<node> dst=<eui> dst_node=bridge rssi=-85.5 lqi=12 freqest=-13 head=42ee17`.
The host prints the addresses as the head holds them. A field that the head cannot hold, because
the frame control is reserved or of another type, the head is too short, or the address lies in the
encrypted part, reads `?`. A bad header never removes the
record. See [Operation](OPERATION.md#bad-crc-frames-in-the-log) for how to read it. A host that never
sends the switch never gets a record, and a host at level 1 never gets the type `03`, so an older
host reads the poll as before. The records exist for a queued job only. `CMD_CSLTX` keeps its
reply layout.

### Channel access

The bridge listens before it transmits only when the host turns the listen on (`CMD_LBT`, daemon
flag `--lbt`). The switch is off by default. With the switch on, the firmware listens before the
first frame of a CSL job. A level above the threshold (default -80 dBm) answers the job with
status `0x1b`, which is `cc1101.ErrCSLTxBusy`. The job goes back to its queue and the daemon
sends it again after 2 s. The health field `lbt.busy` counts these answers. The threshold follows
the ETSI clear channel limit for a 200 kHz channel: -79 dBm (EN 300 220-2, polite spectrum
access, with a listen of 160 us at least). A lower threshold is allowed and defers more.

The switch is off because a listen that ended where the train starts lowered the share of CSL
jobs that a device answered from 81.7 % to 43.9 % in the bisection of firmware v2.8. The cause
is open. Only one job found the channel busy in that run. A run of 15 minutes on 2026-12-30, with the
steered train, does not show the loss: the devices answered 194 of 196 jobs
([Listen before talk](OPERATION.md#listen-before-talk)).

An Enhanced ACK goes out without a listen. The commercial coordinator sends it 0 to 1 ms after the
end of the Data frame, and the device waits for it in that window. A listen needs the receiver to
settle (about 230 us, calculated and not measured) and 160 us of measurement, and the ACK would
miss the window. The peer has just used the channel, so the ACK is the second half of a dialogue
that the peer started. The firmware counts the ACK in its airtime count. The standard has no
text that exempts an ACK from the listen: this is a decision of the project, not a rule of the
standard.

The cumulative limit of the band is 1 % of an hour, 36 s, in a 200 kHz channel, and 100 s an hour
with a listen before talk (EN 300 220-2, clause 4.6). The firmware counts the time on air of every
frame. The airtime limit is optional and off by default: the firmware then has no budget and
refuses nothing, because a plant of 9 devices needs about 100 to 120 s an hour. The limit is alpha
and not verified on a plant: [status and help wanted](https://github.com/CappyT/freedo/issues/42). With it, the host sends the
budget (36000 ms, or 100000 ms with `--lbt`) in the airtime load of `CMD_AIRTIME`: 126 bytes, the
61 buckets and the budget as `uint32` big endian. The firmware refuses a transmission above the
budget with `1D`, and has no budget after a reset. See [Airtime budget](OPERATION.md#airtime-budget).

The commercial bridge is above the 1 % too. On the same plant of 9 devices, in receive only, it was
on air 92 and 103 s an hour in two windows with no command from the app (34 and 25 minutes, capture
of 2026-12-03): wake-up frames 82 and 93 s, Data frames 6 s, Enhanced ACKs 4 s. It sent about 660
wake-up trains an hour. About 375 of them went to the wall thermostat, which sends a boiler report
about each 10 s that the bridge answers. A train is 21 frames long (median). About 50 trains an hour
are 1 s long, and they hold half of the wake-up frames. The bridge forwarded about 20 zone measures
an hour.

### FREQEST and autotune

This module has a stable offset of -13 FSCTRL0 units of 1.587 kHz each. The measurement ran at
FSCTRL0 0x40 and FOCCFG 0x16 over 5 minutes of receive with the commercial coordinator on:

| frames | n | mean | sd | clipped at -21 |
|---|---|---|---|---|
| WakeUp train, coordinator, 12 bytes | 2215 | -13.0 | 0.6 | 0 |
| Data, isolated valve and thermostat uplinks | 17 | -13.0 | 0.0 | 0 |
| Data, coordinator, 60 bytes or more | 14 | -11.7 | 6.3 | 14% |
| Data, coordinator, under 60 bytes | 13 | -11.1 | 1.4 | 0 |
| Enhanced ACK, coordinator | 23 | -14.5 | 7.0 | 17% |

FSCTRL0 0x33 leaves a residual of 0. Of 823 WakeUp frames, 710 read exactly 0, with sd 0.8.
Long Data frames read mean +1.0 with sd 1.6. Frame length is not the discriminator, because
the WakeUp frames are the shortest and the cleanest. An isolated frame reads the offset
exactly. A coordinator frame that follows another frame within about 25 ms scatters and clips
at the FOC limit (BW/4 = 21 units). Two cases: a Data frame after the wake-up train, and an
Enhanced ACK after a device uplink.

FOCCFG stays 0x16. The value 0x36 (FOC_BS_CS_GATE=1) makes the WakeUp sd bimodal at 1.4,
disables the estimate on the Enhanced ACK (which then reads a constant 0), and loses 46% of
the WakeUp frames. A tune misses this module in three cases: it rejects a correction above 12
units; it wants 2 sources within 15 s while Data frames arrive at about 10 per minute; or it
probes FSCTRL0 0x50, where the residual of -29 is past the FOC limit.

`cc1101.TuneSample` reads a frame that the tune may use: a CRC-OK frame that carries a FREQEST
byte and that `freqSource` labels. `freqSource` labels the Data frame (first byte 0x69 or 0x79)
with its source address and the Broadcast frame (0x49 0xe8) with its source address. It labels
the WakeUp frame (0x25), which carries no source address, with the fixed label `coordinator`.
The Enhanced ACK (0x42 0xee) stays out.

`cc1101.TuneCorrection` drops the readings with `|FreqEst| >= 20`, takes one median per source,
and returns the median across sources with the number of readings it kept. When at least a third
of the readings clip on one side, the drop removes the readings that carry the offset. In that
case it returns the clip value as the correction, and the caller writes the register. `TuneWant`
is 20, `TuneMin` is 5, `TuneDeadband` is 4.

Firmware v2.2 reports FREQEST on all four receive paths. The stream frame keeps
its own marker byte. The CMD_RECV response, the AUTOACK response and the CSLQUEUE
inbound record append the register after the LQI/CRC byte, so the blob reads
`[len][payload][rssi][lqi][freqest]`. The firmware reads the register once, at
the instant the FIFO pump completes the frame, and every path copies that byte.
`RxFrame.HasFreqEst` says whether a reading is there, so the host runs on v2 as
well.

The daemon seeds FSCTRL0 at start from the `meta` table under `fsctrl0`. With a stored value the
register then holds; the live radio moves it only while it measures a calibration. The Tado bridge,
valve and thermostat firmware keep one constant register table with FSCTRL0 0, and the hardware FOC
(FOCCFG 0x16) absorbs the offset of each device. This module
sits about +81 kHz off (FSCTRL0 0x33), outside the FOC range, so it needs a static trim.

The trim is a passive calibration, once per chip. Without a stored value, the live radio measures it
from the CMD_RECV and AUTOACK frames with the same rounds as `Bridge.Autotune`: a round completes on
`TuneWant` usable readings, or on `TuneWant` readings that clip on one side, and the write saturates
at the int8 limits of the register. The live measurement starts from `TuneDefault` (0x34), which the
daemon seeds without a stored value and `POST /api/radio/calibrate` writes back before it samples. It
moves the register only for a correction outside `TuneAccept` (8 units, half the FOC margin of 21);
`Bridge.Autotune` keeps `TuneDeadband`. The daemon stores the result under `fsctrl0`. The CSL inbound
frames stay out (see below). `freedo-dev autotune` runs
`Bridge.Autotune` on a bench, in receive only. `GET /api/health` reports `fsctrl0`, `calibrated` and
`calibration` in live mode. The bootstrap key `radio_tune` is accepted and ignored, with one warning at start.

Apart from the calibration, FREQEST is telemetry. `tune_debug` (`--tune-debug`) logs one line per received frame that
`TuneSample` labels, on the CMD_RECV, AUTOACK and CSL inbound paths. The line shows the time since
the previous frame of that source and since our own last transmission. A CSL inbound frame arrives
right after our own transmission, before the FOC loop converges. With TX armed, those frames spread
the per-source medians from -14 to +15 units. The same devices read 0 in passive receive at the same
FSCTRL0.

On air, the live measurement reads about -5 units against the passive bench value. Measurement of
2026-11-02, release 0.12.0-beta.1, on the plant of the owner, with a module whose passive bench value
is FSCTRL0 0x34: `POST /api/radio/calibrate` logged `round 1: correction -5 on 20 frames of 9
sources, FSCTRL0 0x34 -> 0x2f`, then `FSCTRL0 0x2f measured on 20 frames of 8 sources, stored`. The
readings came from the CMD_RECV and AUTOACK paths while the daemon transmitted. The live
measurement is therefore accepted only inside `TuneAccept`: from 0x34 that reading leaves the
register where it is.

The reading depends on the SPI traffic of the bridge itself. In receive only, on the same module
at FSCTRL0 0x34, with the commercial coordinator on, the median of each kind of frame changed with
the firmware build and not with the sender (captures of 2026-12-02 and 2026-12-03):

| Firmware build | Device Data | Device ACK | Coordinator ACK |
| --- | --- | --- | --- |
| Release 0.12.0-beta.13 | -1 | +5 | +1 |
| First bench build, a transfer for each byte of the FIFO read | 0 | 0 | 0 |
| Second bench build, a transfer for each byte, default or strongest drive (12 captures) | -4 to -6 | -4 to -8 | -4 to -7 |
| Second bench build, FIFO read in one transfer, weakest drive (4 captures between the ones above) | -1 | -1 to 0 | -1.5 to -1 |
| Tree build with the quiet SPI lines (17 minutes) | 0 (591 frames) | -1 (541) | -1 (616) |

The three builds of the first rows read the FIFO in the same way and differ in the timing of
their SPI accesses. So the SPI accesses of the bridge around a frame move the reading by up to 6
units, about 10 kHz. With the quiet SPI lines of "Weak frames and the RX FIFO read" every kind
of frame reads 0 or -1. The -5 of the live measurement fits this effect. It is not measured
again with the transmitter on: [issue 30](https://github.com/CappyT/freedo/issues/30).

### Weak frames and the RX FIFO read

A frame that fills the RX FIFO to its threshold makes the firmware read the FIFO over SPI while the
rest of the frame is on air. The FIFO holds 64 bytes, so a frame above 61 bytes needs at least one
read while it arrives. On a module on wires, the SPI clock of the ESP32 disturbs the receiver during
that read, and a weak frame loses a bit. Two things keep the frame intact: the firmware keeps the
SPI lines quiet, and the register set of the host loads a higher AGC target.

Every measurement here ran on the plant of the owner, in receive only, with the commercial
coordinator on. The bridge is an ESP32 devkit with a CC1101 module on wires and SPI at 6 MHz. An
Enhanced ACK of the coordinator proves that the coordinator received the Data frame of a device.
Each such frame counts as intact or corrupted at the bridge, at the RSSI that the bridge reads.

The damage. Evening of 2026-12-02, with a transfer for each byte of the FIFO read and the default
drive strength of the pins:

| RSSI of the frame | AGCCTRL2 0x43, AGCCTRL1 0x40 | AGCCTRL2 0x47, AGCCTRL1 0x49 |
|---|---|---|
| -66 dBm or more | 100 of 100 intact | 57 of 57 intact |
| -67 to -69 dBm | 44 of 50 | 16 of 16 |
| -70 to -71 dBm | 21 of 59 | 51 of 56 |
| -72 to -73 dBm | 33 of 72 | 24 of 34 |
| -74 to -75 dBm | 15 of 77 | 8 of 16 |
| -76 to -77 dBm | 5 of 31 | 5 of 16 |
| -78 dBm or less | 0 of 37 | 1 of 17 |

The noise floor reads -102 dBm in the 135 kHz filter, so thermal noise is not the limit at -72 dBm.

The corrupted copies show where the damage comes from:

- A corrupted copy has one wrong bit in most cases. A repair finds the wrong bits: it flips one or
  two bits, or a burst inside 12 bits, until the CCM MIC and the MAC FCS verify. It repairs 148 of
  the 208 corrupted copies of the first column, and 97 of these have one wrong bit.
- The wrong bits sit where the firmware reads the FIFO. With the threshold at 33 bytes (FIFOTHR
  0x47), 58 of the 209 wrong bits of these copies are in frame byte 32 and 30 in bytes 64 and 65.
  An even spread gives about 3 for each byte.
- The peak follows the threshold. At 56 bytes (0x4D), 72 of 134 wrong bits are in byte 56. At 60
  bytes (0x4E), 13 of 32 are in byte 60. At 4 bytes (0x40) the wrong bits spread over the frame.
- The 29-byte Enhanced ACK of a device puts 32 bytes in the FIFO, under the threshold of 33, so no
  read falls inside it: 29 of 502 arrive corrupted. With the threshold at 4 bytes, 21 of 96 do.
- With IOCFG2 at 0x2F the chip gives no threshold edge. The peak at byte 32 goes away, and 3 of 12
  long frames of the two strongest devices do not arrive, against none of 92.

Four receiver settings leave the share of intact long frames where the Tado values have it (126 of
369, from the 7 devices at -68 dBm or weaker): AGC freeze at the sync word (AGCCTRL0 0x95, 32%), no
frequency offset compensation (FOCCFG 0x14, 31%), a data rate offset compensation of 3.125% (BSCFG
0x6D, 28%) and the carrier sense gate (FOCCFG 0x36, 32%). A 203 kHz filter (MDMCFG4 0x8A) gives 8%.

The cause. Night of 2026-12-02, a bench firmware with the FIFO read as a switch, the Tado AGC
values, captures of 10 minutes. The level is the one at which half of the copies are intact, from a
logistic fit:

| RX FIFO read | level | wrong bits |
|---|---|---|
| a transfer for each byte, default drive | -72.8 and -70.9 dBm | 49 in 79 frames, 20 in 39 |
| the same, SCK, MOSI and CS at the weakest drive strength | -80.1 dBm | 5 in 69 frames |
| the data bytes in one transfer | -79.3 dBm | 3 in 45 frames |
| at 8 MHz, a transfer for each byte, or one transfer | -74.8 dBm | 30 in 81 frames, 13 in 45 |
| at 2 MHz, one transfer | -74.5 dBm | 33 in 85 frames |

- The weakest drive gains 7.2 dB (standard error 1.4) and the single transfer 6.5 dB (1.6). The
  peaks at bytes 32 and 64 go away with each of them.
- A burst of the clock alone, with CS high, 1.6 ms after each read, makes a second group of wrong
  bits 10 bytes after the read: 7 at bytes 41 to 44, against 1 without the burst. So the clock line
  of the ESP32 does the damage, and the bytes that the chip sends back do not.
- The length of the read is not the cause: 32 bytes take 91 to 99 us with a transfer for each byte
  and 58 to 66 us in one transfer.
- A FIFO read at another clock than the other SPI accesses takes the peaks away and spreads wrong
  bits over the whole frame. The cause is not known, so the read keeps the 6 MHz of every access.
- The SPI link stays clean with the weakest drive: no frame with a good PHY CRC fails the MIC, 0 of
  137 that night and 0 of 406 the next morning.

The cure. The sketch sets SCK, MOSI and CS to the weakest drive strength after `SPI.begin`, and
`ccReadFifo` sends the data bytes of the read in one transfer. The register set of the host loads
AGCCTRL2 0x47 and AGCCTRL1 0x49. Morning of 2026-12-03, a bench firmware with the old read as a
switch, alternated captures of 4 minutes, two for each line, long frames from the 7 devices at -68
dBm or weaker:

| AGCCTRL2, AGCCTRL1 | RX FIFO read | intact | corrupted | at -80 dBm or less |
|---|---|---|---|---|
| 0x43, 0x40 | a transfer for each byte, default drive | 57 of 91 | 22 | 0 of 7 intact |
| 0x43, 0x40 | one transfer, weakest drive | 73 of 93 | 12 | 3 of 3 |
| 0x43, 0x40 | a transfer for each byte, strongest drive | 34 of 96 | 47 | 0 of 14 |
| 0x47, 0x49 | a transfer for each byte, default drive | 46 of 58 | 12 | 1 of 13 |
| 0x47, 0x49 | one transfer, weakest drive | 84 of 86 | 0 | 10 of 10 |

The frames that are neither intact nor corrupted did not arrive. The strongest drive loses 4.3 dB
(standard error 1.0) against the default one. A build of the sketch as it is in this tree, with the
register set of the host, then received 98 of 98 frames intact in 9 minutes, 8 of them at -86 dBm.

AGCCTRL2 0x47 is MAGN_TARGET 7 (42 dB) in place of the 3 (33 dB) of the Tado firmware. With the old
read, in captures of 12 minutes that alternate the two sets, the level at which half of the copies
are intact moves from -72.4 dBm (90 frames) to -74.5 dBm (212 frames): 2.1 dB, standard error 0.7.
Against all four captures with the Tado values of that evening (426 frames, -71.2 dBm) the gain is
3.3 dB, standard error 0.5. Why a higher AGC target helps is not known.

AGCCTRL1 0x49 goes with it. The carrier sense point of the chip follows MAGN_TARGET, 9 dB up by the
datasheet, and MCSM1 CCA_MODE=3 uses that point as a gate before a transmission.
CARRIER_SENSE_ABS_THR at -7 dB, its lowest step, takes 7 dB back. The point itself is not measured:
the traffic of the plant has too few frames near it. Measured with both sets: at -96 dBm and below,
the chip shows a clear channel in all but 2 of about 7900 samples, and it shows a carrier on the
coordinator at -22 dBm. The RSSI reading does not move with MAGN_TARGET. The coordinator reads
-22 dBm and the device with the most frames reads -72 dBm with both values, so the threshold of the
listen before talk keeps its meaning.

FIFOTHR stays 0x47. With the old read, a threshold of 56 bytes moves the level by 0.0 dB (standard
error 0.6, 292 frames): half of the device frames are 75 to 88 bytes long and need one read in any
case. It also leaves 1.3 ms between the threshold and the overflow of the FIFO, in place of 5 ms.

Open points. The path of the clock into the receiver is not measured: the antenna, or the supply of
the module. The disturbance changes from one day to the next: with the old read and the Tado values,
35 to 41% of the long frames from the weak devices were intact in the night and 63% the next
morning. The cause of that change is not known.
