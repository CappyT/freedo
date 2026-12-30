# Changelog

This add-on follows every release of freedo. A stable release has its notes in the
[changelog of the stable add-on](https://github.com/CappyT/freedo/blob/main/addon/CHANGELOG.md). A
pre-release has its notes here.

## 0.7.0-beta.1

- Daemon: a user reset ends an open window of any source, also one that a valve detected. A window
  sensor that closes ends only the hold that Home Assistant set.
- Dashboard: the room settings hold the room options: open window detection and its time, the away
  temperature, the end rule of a change made on a device, early start, the offset mode, the offset
  and the valve calibration. The page names the options that cost a motor stroke.
- Dashboard: the Boiler page and a banner show the fault codes of the boiler, as numbers.
- Dashboard and Home Assistant use the same words for the end rules, the alerts and the heating
  demand. No entity id and no state value changed.
- Home Assistant: binary sensor Boiler fault, event entity Alert, service `freedo.pair` and switch
  Pairing mode. The integration reloads by itself after a change of the installation.
- Blueprints: notifications for alerts, an open window and a warmer outside temperature; a setback
  in steps with the distance from home; auxiliary heat for a room from another appliance; a monthly
  valve exercise.
- Not run on a real plant yet: this pre-release is the first run.

## 0.7.0-beta.2

- Dashboard: Add device ends with one state that names the paired device and its room. While the
  pairing runs, the page shows only the progress. A device that is already paired shows as paired
  in the list of heard devices and cannot be selected.
- Run on a real plant with 0.7.0-beta.1: the move from the add-on freedo to freedo beta, the
  room options and a room created and deleted from the dashboard, a window that the wall
  thermostat detected and its reset, and a valve paired from the dashboard.

## 0.7.0-beta.3

- Dashboard: the room settings have a Restart action for a valve and for the wall thermostat, with
  a confirmation. The restart command is open to Home Assistant ingress: every Home Assistant
  user who can open the page can restart a device.
- Dashboard: Add device has no default room. The page declares the device, adds it to the room and
  then pairs it, and it sends no pair command when the room is refused. The end state shows the
  room that the daemon holds, and it offers the repair when the chosen room is missing.
- Dashboard: the page reads the join of a device from the frames that verified under the network
  key, or from the learned serial.
- Run on a real plant with 0.7.0-beta.2: a valve paired from the dashboard, and the warning for a
  valve that is not mounted, with no fault alert.

## 0.7.1-beta.1

- Breaking: the add-ons copy no state by themselves. freedo beta imports no copy of the state of the
  add-on freedo at its first start.
- Breaking: the option `import_stable_state` of freedo beta is gone. Home Assistant shows a warning
  for a saved value until you save the configuration once.
- Daemon: `GET /api/state/export` downloads the whole state as one SQLite file.
  `POST /api/state/import?confirm=true` checks such a file, keeps the replaced database in
  `backup/before-import-<time>/` (the three newest stay) and restarts the daemon by itself. A file
  of a newer schema is refused.
- Daemon: with Transmit on, a start less than 250 seconds after an import waits for the rest of
  that time.
- Dashboard: Settings has the section Backup, with Download backup and Restore backup. The backup
  holds the network key.
- In the web interface of the add-on, the backup is for Home Assistant administrators only and
  needs no token. The add-on asks Home Assistant about the user at every request and refuses when
  it gets no answer. Another client needs the API token.
- freedo beta has the permission `homeassistant_api`, to ask Home Assistant whether a user is an
  administrator. With it an add-on can call the whole API of Home Assistant. freedo uses the list
  of the users only.
- The folder `/share/freedo/stable` of older releases holds the network key and nothing reads it.
  The add-on does not delete it: delete it by hand. The log names it at each start.
- The backup did not run on a plant yet: this pre-release is the first run.

## 0.11.0-beta.1

- Daemon: the zone option `owner` (`device` or `coordinator`). With `coordinator`, freedo is the
  owner and the measuring point of the zone: it runs the valve controller with the gains of the
  zone on the outside temperature reading of the zone, answers the measure to its members and
  pushes it to them. The valves follow that demand and no offset on their sensor is needed.
  `PATCH /api/install/zones/{n}` sets it; the install view and `GET /api/zones` show it.
- Daemon: the option is refused on hot water, with `offset_mode setpoint` or with `auto_offset`
  on, and those two are refused on an owned zone.
- Daemon: the log names each zone-plane request that a member of an owned zone sends to the
  coordinator, with the method, the URI and the observe flag.
- Docs: the default weather curve of the flow limit is checked against eight monthly reports of
  the tado cloud of one plant and the value it serves today.
- The zone owner did not run on a plant yet: this pre-release is the first run. The daemon sends
  no observe notification: the first run tells whether the members ask for them.

## 0.11.0-beta.2

- Daemon: the controller of an owned zone resets when its temperature source changes, so the
  gap between the two sensors is no derivative. On the plant the switch from the valve sensor to
  the room thermometer gave a demand of 78 percent for 10 minutes.
- Daemon: the owner pushes its measure to the members every minute. On the plant a valve went
  back to its own sensor between pushes 3 to 5 minutes apart.
- Daemon: the log line of a member request to the owner shows the body of a zone measure.
- Home Assistant: the integration feeds the room thermometer reading to an owned zone, and sets
  no correction when it maps a sensor to one.
- Run on a real plant with 0.11.0-beta.1, one valve zone: the valve read the zone document
  within minutes, sends its own measure to the coordinator about once a minute with no observe,
  answers the pushed measure with 2.05, and took the pushed temperature into its controller.

## 0.11.0-beta.3

- Daemon: the zone measure of the owner carries the humidity tag `0135` of the measuring device,
  as every captured measure does. On the plant the wall thermostat asked the coordinator for the
  measure of the owned zone after its restart and stayed in the frost fallback on an answer
  without the tag, while the answer of a valve ended the fallback within seconds.
- Run on a real plant with 0.11.0-beta.2, one valve zone: with a push every minute the valve
  reports the pushed demand as its own and keeps the pushed temperature.

## 0.11.0-beta.4

- Daemon: a zone the coordinator owns elects no demand reporter. The `015e` record of its
  valves carries the plain role and the reload queues the `d/config` write, so a valve stops
  running its own controller and follows the pushed demand. On the plant an elected valve kept
  its own controller and published 100 % on a satisfied room.
- Daemon: the wall thermostat reads the owner's `z/p` with no query every two minutes; the
  daemon answers it with the measure of the owned zone it serves. An empty answer left it on the
  last demand it knew for 25 minutes.

## 0.11.0-beta.5

- Daemon: the coordinator serves its `z/p` as a CoAP observe. The wall thermostat takes the
  demand of a zone from the observe notifications of the owner alone, and parses no answer
  without the Observe option. The answer to its registration carries Observe, and a NON
  notification follows each change of the measure and at least every 10 minutes. A change of the
  zone owner sends the thermostat its re-read trigger, so it reads the new zone document within
  seconds. `GET /api/zones` lists the observers of an owned zone.

## 0.11.0-beta.6

- Daemon: the checks of the zone owner in `PATCH /api/install/zones/{n}` read the values the request
  leaves, so one request moves a zone between the correction methods.
- Dashboard: the room settings hold one Temperature correction select: none, continuous shift, valve
  calibration, or the coordinator measures the room. The offset mode select stays for config and
  dbg2. The calibration hours show only in valve calibration.
- Home Assistant: the select Room temperature correction offers Coordinator measures the room.
- Run on a real plant with 0.11.0-beta.5: after a reboot of the wall thermostat, it registered its
  observe on the coordinator-owned room with a zero-length Observe option, took the notifications,
  and the circuit followed the coordinator demand within a minute. The thermostat did not put any
  room in fallback after that reboot.

## 0.11.0-beta.7

- Daemon: the observe registrations of an owned zone survive a restart of the daemon. The wall
  thermostat keeps its registration across our restart and ignores a notification under an
  unknown token or a lower sequence, so the daemon stores token and sequence and notifies at its
  first step after the start. Before, the thermostat held the last demand it got for up to 30
  minutes after an add-on update.
- Run on a real plant with 0.11.0-beta.6: the room settings and the Home Assistant select move a
  room between the correction methods in one request.

## 0.11.0-beta.8

- Daemon: the room temperature readings survive a restart of the daemon while they are fresh, so
  the controller of an owned zone runs at its first step after the start. On the plant with
  0.11.0-beta.7 the restored observe registration waited 10 minutes for the first valve report,
  because Home Assistant sends a reading again only on a change of the sensor or every 15 minutes.
- Run on a real plant with 0.11.0-beta.7: after a restart of the daemon the wall thermostat kept
  its observe registration, and the first notification under the stored token and the next
  sequence was taken.

## 0.11.0-beta.9

- Daemon: the flow limit moves when the curve value before the rounding is `flow_hysteresis_c`
  from the served one. On the plant the default curve moved the limit between 48 and 49 C every 30
  minutes at 13 C outdoor, and each change made the wall thermostat reload its configuration and
  hold its rooms in frost fallback for up to 4 minutes. A cut of the flow adaptation that ends is
  still served at once.
- Daemon: each room that freedo owns names its own measure path, `/z<N>`, in its zone document.
  The wall thermostat keeps one observe subscription per peer and path, so with one shared `z/p`
  the registrations of several owned rooms replaced each other and the rooms fell back in turn.
- Dashboard: the hint of the temperature correction "freedo owns the room" no longer says that the
  mode is not verified on air.
- Run on a real plant with 0.11.0-beta.8: Living room (two valves) and Hall (wall thermostat and a
  valve) on the coordinator as owner, on the Home Assistant thermometers.

## 0.11.0-beta.10

- Daemon: the ETag of the wall thermostat's `d/config` hashes the measure path of each room it
  serves. The thermostat reloads its observe registrations only after a new `d/config`: with
  0.11.0-beta.9 it read the zone documents with `/z<N>` at its hourly check and stayed on the
  old `z/p`. The first start of this version moves the ETag once, and the thermostat registers on
  the new paths within seconds.
- Run on a real plant with 0.11.0-beta.9: the valves read `/z<N>` and take the measure from
  `GET z<N>?lid=N`. The flow limit did not move on the default curve for 45 minutes at a steady
  outdoor temperature.

## 0.11.0-beta.11

- Home Assistant: a repair issue Room thermometers ignored lists the rooms whose temperature
  sensor freedo ignores, because their Room temperature correction is None. On a real plant two
  rooms had a sensor mapped and the daemon refused every reading, with no sign in the interface.
- Home Assistant: the page of a room in Configure shows the correction outside the closed
  section, with one line for each of the four methods.
- Dashboard: the room screen shows the room temperature from Home Assistant, its sensor, its age
  and the method that uses it. When freedo ignores the sensor, the line says so and opens the
  correction of the room.
- Daemon: `GET /api/zones` shows in `externalTemp.refused` the last reading that a zone refused.
- Docs: the integration README compares the four methods: who regulates the room, what the valve
  sensor does, what freedo writes, radio, and state on air.
- Run on a real plant with 0.11.0-beta.10: six rooms on the coordinator as owner, on the Home
  Assistant thermometers. The wall thermostat holds one observe registration for each room.

## 0.11.0-beta.12

- A heating room has one room temperature source: a device of the room, or the Home Assistant
  thermometer with the coordinator as owner. freedo no longer runs Continuous shift (offset mode
  `setpoint`) and Valve calibration (`auto_offset`). A Home Assistant automation or Better
  Thermostat writes a correction from a sensor through the Offset number entity.
- Daemon: the first start of this version moves each room in offset mode `setpoint` to `config`.
  It deletes the `auto_offset` options, the stored shifts and the stored calibration, and logs one
  line for each room it changes. The first start that transmits writes the valves of those rooms
  again without the shift. An import releases no shift.
- Daemon: `PATCH /api/install/zones/{n}` refuses `offset_mode` `setpoint`, `auto_offset` and
  `auto_offset_interval_sec`. `POST /api/zones/{n}/temperature` takes a reading only on a room the
  coordinator owns. `GET /api/zones` drops `autoOffset` and, in `externalTemp`, `shiftC`,
  `wantedC`, `offsetC` and `learnInUse`: `inUse` says that the controller and the learners read
  the reading.
- Home Assistant: the select Temperature source of a room lists the devices of the room and the
  Home Assistant sensors. A sensor makes the coordinator the owner of the room, a device gives the
  room back to that device. The select Room temperature correction, the switch Valve calibration
  and the number Calibration are gone: delete their entities from the registry. The sensor
  Temperature source state says `device` for a room a device owns.
- Dashboard: the room settings show one select, who measures the room: the devices of the room,
  or the Home Assistant thermometer. The offset and the offset mode sit under Advanced.

## 0.11.0-beta.13

- Home Assistant: the setup of the integration removes from the entity registry the select Room
  temperature correction, the switch Valve calibration and the number Calibration of each heating
  room.
- Dashboard: the room note names the wall thermostat when it is the device that measures the room.
- Daemon: the migration of a room in offset mode `setpoint` was exercised on the 0.11.0-beta.11 and
  0.11.0-beta.12 binaries with a recorded bridge: the first start that transmits writes the program
  unshifted to the zone writer. A release write that a restart interrupts goes out again as a plain
  rewrite, so a running manual overlay keeps the old shift until it ends.

## 0.12.0-beta.1

- Daemon: the receiver calibrates itself. Without a stored calibration, the radio works on the
  register default and measures FSCTRL0 on the uplinks of the paired devices, writes it while it
  runs and stores it for the next start. You no longer stop the daemon to run `freedo-dev autotune`.
- Daemon: `GET /api/health` replaces `warning` with `calibration`: `state` (`stored`, `measuring` or
  `measured`) and, while it measures, `readings` and `want`. `calibrated` is `true` for a stored or
  a measured calibration.
- Daemon: `POST /api/radio/calibrate` forgets the stored calibration and measures it again. It
  answers `409` outside live mode. Under ingress it needs no token for a Home Assistant
  administrator, like the export and the import of the state.
- Dashboard: the setup page shows the state of the receiver calibration inside the Radio step, with
  the count of the readings while it measures, and a button Calibrate again. The Settings page shows
  the state in the row Radio calibrated.

## 0.12.0-beta.2

- Daemon: without a stored calibration the receiver starts on FSCTRL0 0x34, the register of this
  radio module, and the measurement starts from there.
- Daemon: the receiver calibration moves the register only for a correction outside +-8 units. On
  air the measurement read about 5 units off the bench value, and a correction inside the band ends
  the measurement on the current register.
- Daemon: `POST /api/radio/calibrate` sets the register back to 0x34 before it measures again.

## 0.12.0-beta.3

- Daemon: the controller gain suggestion (`GET /api/zones/{n}/pid-suggestion`) fits the heat-ups
  of a room that freedo owns on the demand it pushes (`40a0`), with the episodes of the real plant
  as test fixtures. On the plant two rooms give a confident suggestion. A room a device owns gives
  a weak suggestion with a reason: the controller period of the valve is not verified on air.
- Daemon: on a room freedo owns, the recorder samples the controller step, opens a heat episode at
  each demand onset (stored with a rise of at least 0.3 C, at most 8 per room, outside the zone
  report), and ends an episode when the owner or the temperature source changes, when the
  members are silent or when the Home Assistant reading is stale.
- Dashboard: the room settings show the controller gains under Advanced: the current gains, the
  suggestion with the fit and the model, a button to apply it, and the defaults.

## 0.12.0-beta.4

- Daemon: `GET /api/boiler` reports `Fault`, `true` for any fault of the last `hvac/codes` report,
  also a fault without a code. `FaultCodes` lists the known codes, `[]` with none.
  `DiagnosticCode` is the OEM diagnostic code (OpenTherm id 115), which is no fault. `FaultCode` is
  removed.
- Home Assistant: the binary sensor Boiler fault follows `Fault`, so a fault without a code turns it
  on.
- Daemon: the monitor values carry the names of the firmware. `flame_on` replaces `boiler_flag`,
  `flame_current_uA` replaces `boiler`, and `dhw_storage_tank` and `dhw_instantaneous` replace
  `slave_config` and `slave_config_compl`. On a valve, `ambient_light_pct`, `dial_clicks`,
  `dial_pins`, `motor_load_mV` and `motor_run_min_mV` replace `flag0136`, `flag0137`, `flag027a`,
  `valve_ctr_0273` and `valve_ctr_027c`.
- Daemon: the flow limit is no longer cut to tag `0471`, which bounds the DHW setpoint and not the
  heating. The boiler enforces its own maximum.
- Daemon and dashboard: a flow limit is a whole degree. The thermostat drops the fraction.
- Daemon: `PUT d/dbg2/tlvs` carries only the tags `0140`, `0149` and `0158`.
  `GET /api/nodes/{id}/dbg/mem` reads only inside the mapped flash, FICR and UICR, SRAM and
  external flash, and `/api/nodes/{id}/resource` refuses `d/dbg/m`.
- Daemon: `GET` and `POST /api/nodes/{id}/dbg/stats?f=10` or `f=11` read the debug statistics of a
  valve: the time in each state and the radio counters. `GET` sends nothing.
- Dashboard: the open row of a valve folds a section Radio diagnostics: the awake, transmit and
  receive time, the CRC errors, the missing ACKs, the MIC failures, the last RSSI and LQI, and every
  value under Show all. It reads the valve only on request.
- Not run on a real plant yet: the debug statistics. No capture holds functions 10 and 11.

## 0.12.0-beta.5

- Daemon: `GET /api/nodes/{id}/dbg/stats?f=11` adds `delta`, the change of each radio counter
  between the last two reads. Most counters carry their low 16 bits and wrap at 65536, so one
  read counts from an unknown start.
- Dashboard: Radio diagnostics shows the CRC errors, the missing ACKs and the MIC failures between
  the last two reads, with the time between them. Show all keeps the raw values, with a note.
- Daemon: the statistics record the outdoor temperature that Home Assistant pushes, the mean
  indoor temperature of the heating zones and the burner starts. `GET /api/history/energy` adds
  `outdoorC`, `indoorC`, `coverage` and `burnerStarts` to each day, and each zone sample adds
  `outdoorC`. The consumption advisor of a later release compares days with them.
- Daemon: the statistics file moves to schema 2 at start. A daemon before this release refuses
  it and keeps the statistics off: see Schema upgrade and rollback in `docs/OPERATION.md`.
- Daemon: a restart in the slot of the last sample no longer adds that slot to the day a second
  time.
- Run on a real plant with 0.12.0-beta.4: a valve answered functions 10 and 11 of the debug
  statistics, each in one message, with the tags of the static analysis.

## 0.12.0-beta.6

- Dashboard and daemon: a heating room takes its radiator power, `radiator_w`, in watts: the sum
  of the data-sheet values of its radiators, all at the same temperature difference, usually 50 C.
  It is optional. With a power on every heating room, the consumption split weighs each room by it.
- Daemon: `GET /api/history/advice?days=7|28|90` tells where the fuel went: each room, hot water and
  an unattributed part, from the heating demand of each 5-minute sample. It also fits the heat loss
  of the house on the last 90 days: the fuel per degree-hour of indoor to outdoor difference, house
  and room. The model needs 14 days with the outdoor temperature of beta.5, so it answers with a
  reason until about 3 weeks after that upgrade. The route needs the API token: the dashboard
  section comes with the suggestions.
- Daemon: `PUT /api/history` takes `comfortMaxC`, 21 C by default: the comfort target from which the
  coming suggestions propose a degree less.

## 0.12.0-beta.7

- Dashboard: the energy page shows where the fuel of the last 7, 28 or 90 days went, room by room,
  with hot water and the part no room explains, and lists suggestions with the fuel and the money
  at stake. The advisor only suggests: each suggestion links to the page where you change the
  setting.
- Daemon: `GET /api/history/advice` adds `advice`. The suggestions cover heating with a window
  open, heating while away, an open window that no sensor reports (long heating while the air
  dries and the room barely warms, as with a tilted sash and a side contact), comfort targets at or
  above the comfort limit, shallow night setbacks, rooms that never reach their target, and short
  burner cycles. A room heated only by its neighbours gets no suggestion. The savings of a lower
  target need the heat-loss model: about 3 weeks of data with the outdoor temperature of beta.5.
- Dashboard and daemon: a heating room takes `shared_space`, the name of the air volume it shares
  with other rooms, such as an open space. The advisor treats rooms with the same name as one.
- Dashboard: the energy page sets the comfort limit of the advisor, 21 C by default.

## 0.12.0-beta.8

- Daemon: the suggestion of a degree less needs a comfort block on a quarter of the days of the
  window or more, so a one-off boost no longer makes one. Heating with a window open or while away
  makes a suggestion from 15 minutes on.

## 0.12.0-beta.9

- Daemon: the setback suggestion never proposes a night under 18 C. A night already at that target
  or lower makes no suggestion.
- Daemon: the suggestion of a degree less needs a comfort block above the comfort limit, not at it.
- Daemon: a setpoint or setback suggestion comes only with the fuel it would save. Until the model
  has 14 valid days, the advisor shows none.
- Dashboard: a setback suggestion for a room that keeps its comfort target at night says so,
  instead of "cools from 19 to 19".

## 0.12.0-beta.10

- Daemon: a restart within 10 minutes, such as the stop of a Home Assistant backup, keeps the
  controller of each zone the coordinator owns and the last boiler values. The boiler values no
  longer stay unknown until they change, and the demand no longer drops after the backup.

## 0.12.0-beta.11

- **Flash the bridge first.** This release needs bridge firmware v2.11 (`CC1101BRIDGE v2.11`).
  Flash the firmware image of this release before you update the add-on: see
  [Flash a released image](https://github.com/CappyT/freedo/blob/main/firmware/cc1101_bridge/README.md#flash-a-released-image).
  With an older firmware the daemon runs without a radio and reports `radioError` in the health.
- Bridge firmware v2.11: each request carries a CRC, and the bridge counts the airtime of the last
  hour. The daemon loads that count again after a restart.
- Radio: after a restart the bootstrap trains of the devices go out at once, and a user command goes
  before the refreshes. A retransmitted request of a device gets at most one more answer, and never a
  1 s train. The zone notify to the wall thermostat skips a change of the humidity alone.
- Radio: a lost synthesizer lock holds the transmissions and the daemon tries again each minute. The
  receiver calibration runs only on a quiet plant and keeps a new value only when the devices settle
  on it.
- Radio: the health shows the airtime of the last hour and the downlinks per kind.
- Radio: option `airtime_limit`, alpha and off by default. It keeps the hourly airtime under the ETSI
  budget of 36 s. See [#42](https://github.com/CappyT/freedo/issues/42).
- Daemon: a zone keeps an overlay set on a device while another member has not taken it yet, and
  answers a zone state read with it. `/api/nodes` shows the program setpoint of a device in auto
  ([#38](https://github.com/CappyT/freedo/issues/38)).
- Daemon: a plant can run without a boiler connection
  ([#34](https://github.com/CappyT/freedo/issues/34)).
- Daemon: setpoint writes and identify accept the `2.05` answer of VA01 firmware 54.20
  ([#35](https://github.com/CappyT/freedo/pull/35), thanks @GrayTheZebra).
- Dashboard: a schedule block stays in place while its time is typed
  ([#36](https://github.com/CappyT/freedo/pull/36), thanks @aavdiere).

## 0.12.0-beta.12

- Zones: in a room with several devices, only the zone owner gives the room temperature and the
  demand, as in the device firmware. A room owned by a device always has one elected device: the
  declared demand reporter, else the declared measuring device, else a wireless sensor, else the
  wall thermostat, else the first member. The dashboard shows when the device was chosen by default
  ([#45](https://github.com/CappyT/freedo/issues/45)).
- Zones: a late report of a replaced zone block from a member that has not taken the newest block
  no longer undoes a dashboard write, for up to 8 minutes; the member gets the newest block again
  ([#44](https://github.com/CappyT/freedo/issues/44)).
- Wall thermostat: `PUT /api/install/devices/{ref}/interface_module` and a dashboard form set the
  interface module id of a thermostat that lost it. A thermostat with no known id keeps its stored
  id: freedo no longer sends it a configuration without the id
  ([#37](https://github.com/CappyT/freedo/issues/37)).
- Boiler: a boiler fault shows as "Boiler fault" with its code on the home page, the boiler page and
  in Home Assistant, not as a communication warning. A new "Boiler data not updated" warning shows
  when the boiler values stop changing while the rooms ask for heat.
- Boiler: the flow limit changes at most every 2 hours and by at least 2 C, so the wall thermostat
  reads its configuration again less often. Installations with values set by hand keep them.
- Wireless temperature sensor SU02 ([#47](https://github.com/CappyT/freedo/pull/47), thanks @crbain).
- Without a boiler connection, the dashboard hides the heating circuits and the boiler links
  ([#34](https://github.com/CappyT/freedo/issues/34)).
- Dashboard: a saved order for the room tiles ([#43](https://github.com/CappyT/freedo/pull/43),
  thanks @XrobproX), and a +/- button for the fields that take negative values
  ([#49](https://github.com/CappyT/freedo/issues/49)).
- Radio: a zone measure that the thermostat refused for a moment is sent again with a new id, not
  lost. The log lines show the message id and the source of each answer.
- Bridge firmware (optional, still `v2.11`): with the new option `radio_diagnostics` the log shows
  the bad radio frames around each transmission, for link problems
  ([#50](https://github.com/CappyT/freedo/issues/50)). A bridge with the beta.11 firmware works as
  before.

## 0.12.0-beta.13

- Rooms: a device that refuses an overlay write with `4.00` or `4.02` (for example a zone it does
  not know yet) no longer gets the same write every 2 seconds. freedo ends that overlay timer, logs
  one warning with the device, the zone and the write, and asks the device once per hour at most to
  read its configuration again ([#51](https://github.com/CappyT/freedo/issues/51)).
- Radio: a zone measure that the device acked on the radio is sent once per round, not 4 times. A
  late answer counts as delivered, and a `5.03` answer ends the round. The log names a member that
  acks 10 measures in a row with no answer, and again when it answers
  ([#50](https://github.com/CappyT/freedo/issues/50)).
- Rooms (experimental, API only): `measure_push: "change"` on a zone sends the zone measure only when
  the temperature or the demand changes, as the device firmware does, and at least every 5 minutes.
- Rooms: deleting a room owned by freedo no longer fails.
- Bridge firmware (optional, still `v2.11`): with `radio_diagnostics` on, the log names the sender
  and the receiver of each bad radio frame. A bridge with the beta.12 firmware gives the short
  record, as before.

## 0.12.0-beta.14

- Heating: a wall thermostat could stop following the rooms that freedo owns, with no warning, so
  the boiler ignored those rooms. The thermostat firmware drops its subscription of room 1 when it
  registers room 10 (and of room 2 with rooms 20 to 29, and so on). freedo now serves each room on a
  two-digit path (`z01` to `z99`) and asks the thermostat once to read its configuration again.
- Heating: freedo now takes the reset that a thermostat sends for a subscription it no longer
  holds. The log names the room, and `observers[]` of `GET /api/zones` shows `lost`.
- Heating: new alert `heatDemandLost` ("Heat demand lost") on the thermostat in the dashboard, in
  `GET /api/health` and as an event type in Home Assistant, when the thermostat does not subscribe
  again within 35 minutes. freedo then restarts the thermostat by itself, at most once every 2
  hours. With transmit off it only alerts.
- Log: the content of a device error report (`PUT d/<serial>/err`).

## 0.12.0-beta.15

- Heating: freedo serves the room measure on `z<N>` again (`z1`, `z10`), as before beta.14. With
  the two-digit paths of beta.14 the wall thermostat of one plant subscribed to rooms 8 and 10
  only, so the boiler ignored the other rooms. The reset detection, the `heatDemandLost` alert and
  the automatic thermostat restart of beta.14 stay. After the update, freedo asks the wall
  thermostat once to read its configuration again.
- Heating, known limit: a thermostat that subscribes to room 1 and to room 10 (or to room 2 and a
  room from 20 to 29, and so on) drops one of the two about every 30 minutes and subscribes again
  by itself. The log shows each drop, and the alert follows only when it does not subscribe again.

## 0.12.0-beta.16

- Radio: a weak frame of more than 61 bytes could arrive damaged on a bridge that has its radio
  module on wires. The SPI clock of the ESP32 disturbed the receiver while the firmware read the
  frame. The bridge firmware of this release keeps the SPI lines quiet, and the daemon loads a
  higher AGC target. On one plant, 84 of 86 long frames from the 7 weakest devices arrived intact,
  against 57 of 91 before.
- Bridge firmware (still `v2.11`): flash the image of this release to get the quiet SPI lines. The
  daemon also runs with an earlier `v2.11` image.
- Heating: after a start, and after each session request of a device, freedo reads the endpoints
  that the device reports to. It writes its own endpoints when the device holds other endpoints or
  none, as the commercial bridge does. This is the expected end of the sync icon that stays on a
  device.
- API: `GET /api/nodes/{id}/dbg/mem` takes a length of 1 to 134 bytes. The response buffer of the
  device holds 134 bytes, and a longer read wrote past it.
- API, known limit: `POST /api/nodes/{id}/dbg/stats` makes the valve clear 62 bytes after its
  response buffer. Use it for a diagnosis, not in a loop.
- Daemon: a stop signal right after the start gets the whole shutdown, with the final save. The
  log shows a warning when the HTTP requests do not end inside the shutdown budget.
- Not run on a real plant yet: the bridge firmware of this release ran in receive only, and the
  read and the write of the endpoints did not run. This pre-release is the first run.

## 0.12.0-beta.17

- Heating: the wall thermostat keeps every room that freedo owns. Before, a home with room N and a
  room from N0 to N9 (room 1 and room 10, and so on) lost room N for 30 minutes after each read
  of the thermostat configuration. The thermostat frees a subscription whose path starts the path
  of a new one, and freedo served `z1` and `z10`. freedo now serves each room on a two-digit path
  (`z01` to `z99`), and asks the wall thermostat once to read its configuration again. This ends
  the known limit of beta.15.
- Heating: these are the paths of beta.14. On the plant where they failed, the thermostat now
  registers six rooms in 30 s and keeps them. The bridge of beta.14 damaged weak frames, and the
  thermostat is the weakest device of that plant.
- Log: an answer to the endpoint read of beta.16 adds no entry to the unhandled log. Before, each
  answer added 23 entries, which the counter of the dashboard showed.
- Run on a real plant with beta.16, 9 devices, after one day on the commercial bridge: the bridge
  firmware in transmit, and the endpoint read. Each device already held the endpoints of the
  coordinator, so the endpoint write did not run.
- Documentation: how to take a plant back from the commercial bridge, with the times of that run.

## 0.12.0-beta.18

- Home Assistant: with "No boiler connection" on, the integration builds no boiler, flow limit,
  energy or gas entity, and the event Alert raises no boiler fault. The integration reloads when
  the option changes, and the reload removes the entities that an earlier setup built. A blueprint
  that reads the sensor Outdoor temperature needs the outdoor sensor of Home Assistant instead.
- API: `GET /api/boiler` gives `ReportAt`, the time of the last boiler report, and
  `CircuitDemandAt`, the time of the last report of the circuit demand. `GET /api/health` gives
  `link` for each device: the transmissions of the last hour, the acknowledged ones, and `weak`
  from 20 transmissions with less than 80 % acknowledged.
- Dashboard: the Boiler page shows the age of the boiler report and of the circuit demand. The
  device list shows a weak radio link as the state of the device. While another coordinator
  controls the devices, the dashboard shows one banner.
- Run on a real plant with beta.17, one night, 9 devices, the 6 heating rooms owned by freedo:
  17659 of 18520 wake-up trains acknowledged (95.4 %), 15 invalid Enhanced ACKs, no device
  offline, no valve back on its own sensor with `measure_push: change`.
- Bridge firmware: no change since beta.16. A bridge on the image of beta.16 or beta.17 needs no
  flash.
- Not run on a real plant yet: the changes of this release. This pre-release is the first run.

## 0.12.0-beta.19

- Heating: the default weather curve follows the mean outdoor temperature of the last 24 hours. Its
  fit is on monthly means. On the current reading, the daily swing moved the flow limit twice a day
  (49 to 51 C on a plant with a highest flow of 56 C), and each change made the wall thermostat
  register its rooms again and report some of them in frost for 15 to 35 s. A curve of your own
  keeps the current reading. The mean survives a restart. See issue #53.
- API: `GET /api/boiler` gives `flowLimit.outdoor.meanC`, the mean that the default curve follows.
- Dashboard: the chart of the default curve marks the mean.
- Run on a real plant with beta.18, one night, 9 devices, the 6 heating rooms owned by freedo:
  8409 of 8889 wake-up trains acknowledged (94.6 %) from 00:33 to 09:53, about 100 s of airtime an
  hour, no device offline, no boiler fault, no valve back on its own sensor.
- Bridge firmware: no change since beta.16. A bridge on the image of beta.16 or later needs no
  flash.
- Not run on a real plant yet: the changes of this release. This pre-release is the first run.

## 0.12.1-beta.1

- Heating: the heat percent of each room (`heat_pct` in Home Assistant) and the circuit demand
  survive a short restart, as the boiler values do. A Home Assistant backup stops the add-on for a
  few seconds, and the wall thermostat sends the heat percent again only when it moves by 5 points.
  On a plant with a steady demand, `heat_pct` read 0 % for 4 to 8 hours after each nightly backup.
- Boiler data warning: after a short restart with a circuit demand above 0, the 70 minute clock
  starts at the start. A frozen boiler during a steady demand no longer waits for the next demand
  change.
- Bridge firmware: no change since beta.16. A bridge on the image of beta.16 or later needs no
  flash.
- Not run on a real plant yet: the changes of this release. This pre-release is the first run.

## 0.12.1-beta.2

- Radio: the endpoint write after the endpoint read runs. The answer to the read removed the
  write that it had just queued, so a device that held the endpoints of another coordinator kept
  them, and its sync icon stayed on. See issue #55.
- Daemon: with "No boiler connection" on, a wall thermostat without an interface module id raises
  no alert. It drives no boiler, so it needs no id. See issue #34.
- Daemon: a valve that reports a low voltage under motor load (state code 13 or 5, the warning
  `lowVoltage`) raises the low battery alert, whatever its battery voltage at rest. The alert stays
  on while the valve refuses its moves (code 7), and clears when the valve reports another code, as
  after new batteries. On one plant a valve read 84 % at rest and no longer moved. See issue #57.
- Home Assistant: Configure, Changes from Home Assistant sets the end rule of a room temperature
  that a thermostat card, a voice assistant or an automation sets: "Until I end it" (the default),
  "Until the next block", "Until the next automatic change", or "For a set time" from 1 minute to
  7 days. The action `freedo.set_overlay` keeps its own rule. Hot water is not affected. See issue
  #56.
- Bridge firmware: no change since beta.16. A bridge on the image of beta.16 or later needs no
  flash.
- Not run on a real plant yet: the changes of this release. This pre-release is the first run.

## 0.12.1-beta.3

- Dashboard: with "No boiler connection" on, the row of a wall thermostat with no interface module
  id offers no id to choose. The thermostat drives no boiler, so it needs no id. See issue #34.
- Dashboard: the room report and the page Consumption count their days in the time zone of the
  programs, as the daemon does. A browser in another time zone opened the report on another day for
  some hours each day, with no chart.
- Bridge firmware: no change since beta.16. A bridge on the image of beta.16 or later needs no
  flash.
- Not run on a real plant yet: the changes of this release. This pre-release is the first run.

## 0.12.1-beta.4

- Dashboard: the row of a wall thermostat with no interface module id offers no id to choose until
  the page has read the installation. Before, it offered the ids for a moment, also with "No boiler
  connection" on.
- Dashboard: the room report shows the year of a day against the date of the plant, not the date of
  the browser.
- Bridge firmware: no change since beta.16. A bridge on the image of beta.16 or later needs no
  flash.
- Not run on a real plant yet: the changes of this release. This pre-release is the first run.

## 0.12.1-beta.5

- Wall thermostat: with "No boiler connection" on, the device page offers "Clear the id" for an
  interface module id set by mistake. Clear it while the room calls for no heat: the relay keeps
  its last state. See issue #37.
- Radio bridge over Wi-Fi: the bridge can join a network, and the daemon reaches it over an
  encrypted link. Set `bridge_address` and `bridge_key` in the add-on. See docs/OPERATION.md.
- Radio bridge update: Settings, Radio bridge writes the bridge firmware of this release, over USB
  or Wi-Fi. A bridge goes back to its previous image when the radio does not start on the new one.
  A bridge on the image of beta.16 cannot update itself: flash this image once over USB. The update
  then fails after a few seconds with that message, and the radio goes on with the old image.
- Bridge firmware: boards with an SX1276 radio, next to the CC1101.
- A valve that answers 4.06 to the read of its external interface endpoints gets the endpoints of
  freedo, and a read with no answer goes out again after 10 minutes.
- A zone learned from old traffic no longer wins over the zone of the installation.
- The daemon resets a bridge that answers at no baud rate through RTS.
- Bridge firmware: changed since beta.16. The CC1101 path ran on the owner's plant.
- Not run on a real plant yet: the release of the bridge image with the add-on. This pre-release
  is the first run.

## 0.12.1-beta.6

- Import from tado: rooms, their active schedule, window detection, early start, the end rule of a
  change on a device and the away temperature come from the tado cloud. Start it in Settings or First
  setup of the dashboard, or in Configure of the integration. You log in on the website of tado, and
  freedo stores no password and no token. Devices are not part of it: each one still pairs. See issue
  #5.
- Radio bridge setup: Settings installs the bridge firmware on a new board, with no esptool. The
  board is on USB at Home Assistant, or at the computer with the browser (Chrome, Edge or Firefox,
  over HTTPS). The setup can also move the bridge and the add-on to Wi-Fi.
- A bridge on an image before beta.5 gets the new one over USB from Settings too.
- A room with no device takes a schedule and a temperature. A device that joins receives them.
- Bridge firmware: a job waits for the next sample of a device when the periodic broadcast of a
  device with no coordinator would cover it. This helps while you move a plant to freedo.
- Bridge firmware: boards with a 26 MHz crystal work. Before, they answered at no baud rate.
- API: `POST /api/nodes/{id}/config/resend` has a device read its configuration again. A config
  write that changes nothing answers `"queued": false`. See issue #44.
- Bridge firmware: changed since beta.5. The broadcast change ran on the owner's plant. The crystal
  check has not run on a 40 MHz board yet. After an update from Settings, a bridge that does not
  answer goes back to its previous image after 3 minutes.
- Not run on a real plant yet: an import from a real tado account, and the installation on a board
  with a CC1101. This pre-release is the first run.

## 0.12.4-beta.1

- Bridge firmware: fewer lost messages to the devices. A device missed about 40 % of the messages when the
  moment it listens fell in a short dead zone of the wake-up signal. The bridge now starts the signal up
  to 4 ms earlier to avoid that zone. It works on a CC1101 board. An SX1276 board works as before. See
  issue #73.
- Bridge firmware: changed since 0.12.3. Update it from Settings, Radio bridge. A bridge that does not
  answer goes back to its previous image after 3 minutes.
- Not run on a real plant yet: the new timing. This pre-release is the first run.

## 0.12.5-beta.1

- Radio: option `listen_before_talk`, alpha and off by default. The bridge listens before it starts a
  message to a device, and waits while the channel is busy. In a run of 15 minutes on a plant with 9
  devices, 208 of 211 listens found the channel clear and the devices answered 194 of 196 messages. A
  test of a full day is still missing. `lbt.counts` in `GET /api/health` shows why the bridge waited.
  See issue #42.
- Change notification: a switch for the wall thermostat RU02, in the dashboard and in the integration, and
  the switch of the valve VA02 in the dashboard too. The device shows an animation on a manual change. The
  switch of the RU02 is experimental and not tested with a boiler. In Home Assistant it is disabled by
  default. Thanks to @XrobproX. See issue #71.
- Bridge firmware: changed since 0.12.4, for the counts of the listen before talk. Update it from
  Settings, Radio bridge. A bridge that does not answer goes back to its previous image after 3 minutes.
