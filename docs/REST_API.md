# SensorHub REST API

This document describes the HTTP API implemented by SensorHub. It is intended
for clients written in any language that can make HTTP requests and process
JSON.

## Connecting to a hub

The service listens on TCP port `5000`. Use the hub's hostname or IP address
as the base URL, for example:

```text
http://sensorhub.local:5000
```

During Wi-Fi setup, connect to the SensorHub hotspot and use:

```text
http://10.42.0.1:5000
```

The hostname may be discoverable on the local network through Bonjour/mDNS.
Every hub has its own sensor database. Requests below are relative to the base
URL and do not require a trailing slash.

## Transport and authentication

By default, the service uses unauthenticated HTTP. HTTP does not encrypt
requests or responses; do not send Wi-Fi passwords over an untrusted network.

HTTPS and bearer-token authentication are enabled together by setting all of
these environment variables for the SensorHub service:

- `REST_TLS_CERT`: path to the TLS certificate PEM file.
- `REST_TLS_KEY`: path to its private key PEM file.
- `REST_BEARER_TOKEN`: a token at least 32 characters long.

If any but not all of the variables are set, the REST service does not start.
Secure mode uses HTTPS (TLS 1.2 or newer) and requires this header on every
request, including reads. Construct its value from these components in order:
the scheme name `Bearer`, one space, and the configured token.

For a private certificate authority, configure the client to trust that CA.
Never put the bearer token in a URL. The built-in browser Wi-Fi setup page does
not provide a way to enter a bearer token, so use the page with the default
unauthenticated setup mode.

## General behavior

- Send JSON request bodies with `Content-Type: application/json`.
- Successful JSON responses use `Content-Type: application/json`.
- JSON object field names are uppercase where shown below; send those exact
  names for compatibility.
- JSON request bodies are limited to 64 KiB and must contain exactly one JSON
  value.
- There is no pagination or filtering on the sensor-list endpoint.
- An empty result or several validation/not-found errors use HTTP `204 No
  Content`. Per HTTP semantics, a 204 response has no response body; clients
  should use the status code rather than expect the handler's attempted JSON
  error body.
- Other errors generally use a JSON object with an `error` field. The tunnel
  update endpoint uses plain-text errors.

## Endpoints

### `GET /`

Returns the built-in HTML Wi-Fi setup page (`text/html; charset=utf-8`).

### `GET /sensors`

Returns every sensor record as a JSON array:

```json
[
  {
    "ID": 26,
    "TIME": "source timestamp",
    "SENSORID": 12345,
    "MODEL": "example",
    "CHANNEL": "A",
    "BATTERY": 1,
    "TEMPERATURE": 21.5,
    "HUMIDITY": 48.2,
    "WIND_SPEED": 4.2,
    "RAIN_IN": 0.37,
    "RAIN_CHANGE": 0.02,
    "RAIN_HOUR": 0.06,
    "RAIN_DAY": 0.18,
    "RAIN_WEEK": 0.37,
    "RAIN_MONTH": 0.37,
    "RAIN_TIME": "2026-12-10T13:45:00Z",
    "SENSORNAME": "Deck",
    "STATION": "Home",
    "LOCATION": "Deck",
    "DESCRIPTION": "Outside sensor",
    "ACTIVE": 1
  }
]
```

The example values are illustrative. Each object contains the database columns:

| Field | Type | Meaning |
|---|---|---|
| `ID` | integer | Unique database record ID; use this for record updates. |
| `TIME` | string | Source timestamp of the latest stored reading. The API does not normalize its format. |
| `SENSORID` | integer | Sensor's radio ID. |
| `MODEL` | string | Sensor model/type. |
| `CHANNEL` | string | Sensor channel. |
| `BATTERY` | integer | Battery indicator reported for the sensor. |
| `TEMPERATURE` | number | Latest temperature reading in Fahrenheit. |
| `HUMIDITY` | number | Latest relative-humidity reading. |
| `WIND_SPEED` | number or `null` | Latest wind speed in miles per hour. |
| `RAIN_IN` | number or `null` | Latest reported cumulative rainfall counter in inches; this is not a single-interval amount. |
| `RAIN_CHANGE` | number or `null` | Change in `RAIN_IN` from the previous rain report, in inches. It is `null` until a prior counter is available and after a counter reset. |
| `RAIN_HOUR` | number or `null` | Rainfall accumulated from observed counter changes during the current local clock hour, in inches. |
| `RAIN_DAY` | number or `null` | Rainfall accumulated from observed counter changes during the current local calendar day, in inches. |
| `RAIN_WEEK` | number or `null` | Rainfall accumulated from observed counter changes during the current local Monday-to-Sunday week, in inches. |
| `RAIN_MONTH` | number or `null` | Rainfall accumulated from observed counter changes during the current local calendar month, in inches. |
| `RAIN_TIME` | string or `null` | Timestamp associated with the latest reported cumulative rain counter. |
| `SENSORNAME` | string | User-assigned display name. |
| `STATION` | string | Station/hub name associated with the record. |
| `LOCATION` | string | User-assigned location. |
| `DESCRIPTION` | string | User-assigned description. |
| `ACTIVE` | integer | Active flag; `0` is inactive and nonzero values are active. |

Database `NULL` values are returned as JSON `null`. Numeric values may be
integers or decimal numbers depending on the column and reading.

Wind and rain columns are JSON `null` when the sensor has not reported that
measurement. Rain accumulation is derived from differences between successive
`rain_in` counter reports. A counter decrease is treated as a sensor reset:
the new counter becomes the baseline, the change is `null`, and no rainfall is
added for that report. A measured change is assigned to the hour/day/week/month
indicated by its report timestamp; missed reports cannot be apportioned across
period boundaries.

Responses:

- `200 OK`: array of records.
- `204 No Content`: no sensor records.
- `500 Internal Server Error`: `{"error":"Database error"}`.

### `GET /sensor/{id}`

Returns one sensor record using its positive database `ID`, with the same
fields as an item in `GET /sensors`.

Examples:

```text
GET /sensor/26
GET /sensor/999
```

Responses:

- `200 OK`: the matching record as a JSON object.
- `204 No Content`: invalid/non-positive ID or no matching record.
- `500 Internal Server Error`: `{"error":"Database error"}`.

### `GET /station`

Returns the first non-empty station name found in the sensor table:

```json
{"STATION":"Home"}
```

Responses:

- `200 OK`: station object.
- `204 No Content`: no station is set.
- `500 Internal Server Error`: `{"error":"Database error"}`.

### `GET /station/{station}/weather`

Returns the latest wind and rain values for every sensor record belonging to
the named station. `station` is the `STATION` value returned by `GET /station`.
Wind speed is in miles per hour; rainfall values are in inches. `RAIN_TIME`
is the timestamp of the most recent report containing a rain counter. Fields
not reported by a sensor are JSON `null`.

```json
{
  "STATION": "Home",
  "SENSORS": [
    {
      "SENSORID": 12345,
      "MODEL": "Acurite-5n1",
      "TIME": "2026-12-10T13:45:00Z",
      "SENSORNAME": "Deck",
      "RAIN_TIME": "2026-12-10T13:45:00Z",
      "WIND_SPEED": 4.2,
      "RAIN_IN": 0.37,
      "RAIN_CHANGE": 0.02,
      "RAIN_HOUR": 0.06,
      "RAIN_DAY": 0.18,
      "RAIN_WEEK": 0.37,
      "RAIN_MONTH": 0.37
    }
  ]
}
```

The rain totals are accumulated from observed increases in the sensor's
cumulative `rain_in` counter. They reset at the corresponding local clock
hour, day, Monday-to-Sunday week, and month. If the counter resets or loses
power, the next lower value establishes a new baseline and contributes no
change; subsequent increases are counted normally.

Responses:

- `200 OK`: station and its sensor weather records.
- `204 No Content`: no sensor records for that station.
- `400 Bad Request`: empty station name.
- `500 Internal Server Error`: `{"error":"Database error"}`.

### `GET /ssids`

Scans for currently visible Wi-Fi networks and returns a de-duplicated JSON
array of SSID strings:

```json
["Home WiFi", "Guest WiFi"]
```

Responses:

- `200 OK`: array of SSIDs.
- `204 No Content`: no SSIDs found.
- `500 Internal Server Error`: `{"error":"Failed to list networks"}`; for
  example, the scan utility may be unavailable or the Wi-Fi device may not be
  ready.

### `POST /connect-ssid`

Connects the hub to the requested Wi-Fi network. The SSID is trimmed of
surrounding whitespace. An empty password is allowed for an open network.
Connection is attempted up to three times, with a three-second delay between
failed attempts. On success, the SSID is persisted in the hub configuration.

Request:

```json
{
  "SSID": "Home WiFi",
  "password": "example-password"
}
```

Responses:

- `200 OK`: `{"message":"Connected successfully","SSID":"Home WiFi"}`.
- `400 Bad Request`: invalid JSON (`{"error":"JSON decode error"}`) or an
  empty/missing SSID (`{"error":"SSID is required"}`).
- `408 Request Timeout`: request canceled while waiting between attempts
  (`{"error":"Connection attempt canceled"}`).
- `500 Internal Server Error`: failed connection after three attempts, or
  connection succeeded but saving the SSID failed.

This operation changes the hub's network connection. A client connected via
the setup hotspot may lose its connection to the API after a successful
request.

### `POST /pinggy-tunnel`

Replaces every `<placeholder>` occurrence in the hub's
`/usr/local/bin/pinggy_tunnel.sh` script with the supplied string. This is
intended to configure the Pinggy tunnel script; the hub must have that script
and placeholder installed. The value is inserted as-is, so only send a
trusted, correctly formatted configuration value. `value` should be a string;
if omitted or `null`, it is treated as an empty string.

Request:

```json
{"value":"your-tunnel-configuration"}
```

Responses:

- `200 OK`: `{"status":"updated"}`.
- `400 Bad Request`: invalid JSON; the response is plain text.
- `500 Internal Server Error`: the script cannot be read or updated, or no
  placeholder exists; the response is plain text.

### `PATCH /sensor/rename`

Updates only the display name for an existing sensor. The `ID` must be a
positive database ID. `SENSORNAME` may be an empty string.

Request:

```json
{"ID":26,"SENSORNAME":"Patio"}
```

Responses:

- `200 OK`: `{"message":"Sensor 26 updated","SENSORNAME":"Patio"}`.
- `204 No Content`: invalid JSON, invalid or unknown ID, or a database error.

### `PATCH /sensor/full`

Updates the display name, location, description, and active flag for an
existing sensor. All four fields are written on every request:

```json
{
  "ID": 26,
  "SENSORNAME": "Patio",
  "LOCATION": "East wall",
  "DESCRIPTION": "Sheltered from rain",
  "ACTIVE": 1
}
```

`ID` must resolve to a positive integer; a positive numeric string is also
accepted. Numeric JSON values are converted to integers.
`ACTIVE` is normalized to an integer; omitted or unparseable values become `0`.
If `LOCATION` or `DESCRIPTION` is missing or empty, it is stored as a single
space. Missing or non-string name/location/description values are treated as
empty strings (with the location/description fallback described above).

Responses:

- `200 OK`: updated values in a JSON object, for example:
  `{"message":"Sensor {id} updated","SENSORNAME":"Patio","LOCATION":"East wall","DESCRIPTION":"Sheltered from rain","ACTIVE":1}`.
  The literal `{id}` in the message is the current response text.
- `204 No Content`: invalid JSON, invalid or unknown ID, or a database error.

### `PATCH /hostname`

Changes the system hostname and restarts the Avahi daemon so the local
network's mDNS name is updated. Hostnames may contain dot-separated labels;
each label must be 1 to 63 characters, start and end with an ASCII letter or
digit, and may contain hyphens internally.

Request:

```json
{"HOSTNAME":"sensorhub-kitchen"}
```

Responses:

- `200 OK`: `{"message":"Hostname updated","HOSTNAME":"sensorhub-kitchen"}`.
- `204 No Content`: invalid JSON or invalid hostname.
- `500 Internal Server Error`: setting the hostname or restarting Avahi
  failed.

## Example requests

The following examples use `curl`; any HTTP client can send the same method,
path, headers, and JSON body:

```sh
BASE_URL="http://sensorhub.local:5000"

curl "$BASE_URL/sensors"
curl "$BASE_URL/sensor/26"
curl "$BASE_URL/station"

curl -X PATCH "$BASE_URL/sensor/rename" \
  -H "Content-Type: application/json" \
  -d '{"ID":26,"SENSORNAME":"Patio"}'

curl -X PATCH "$BASE_URL/sensor/full" \
  -H "Content-Type: application/json" \
  -d '{"ID":26,"SENSORNAME":"Patio","LOCATION":"East wall","DESCRIPTION":"Outside","ACTIVE":1}'
```

In secure mode, use an `https://` base URL and include the `Authorization`
header described above on every request. Configure `curl` with the appropriate
CA certificate when the hub uses a private certificate.


## Weather additions in 1.2.0

Use the database `ID` from `/sensors` in the following routes. The radio
`SENSORID` can recur across stations, models and channels. The station
weather response now includes `ID` and `CHANNEL` for this reason.

| GET route | Result |
| --- | --- |
| `/sensor/{id}/weather` | Same current object and 204 behavior as `/sensor/{id}` |
| `/sensor/{id}/history` | Array of accepted weather observations |
| `/sensor/{id}/statistics?period=hour` | Array of period summaries. Choose hour, day (default), week, month or year (wind only) |

Archive queries support optional RFC3339 `start` (inclusive) and `end`
(exclusive), applied to observation time or period **start**. Example:
`/sensor/13/history?start=2026-01-01T00:00:00Z&end=2026-01-02T00:00:00Z`.
Results are newest first, up to 500 per request. Use `offset=500` for
the next page. Keep the same end time when paging. Empty results return
200 and `[]`. Invalid ranges, IDs, offsets or summary periods return 400.

* History includes `READING_ID`, `SENSOR_KEY` (database ID), `TIMESTAMP_UTC`,
  `RAIN_COUNTER`, `RAIN_CHANGE`, `WIND_SPEED`, `WIND_DIRECTION` and `WIND_GUST`.
  Nulls indicate measurements absent from that observation.
* Summaries include `SENSOR_KEY`, `PERIOD_TYPE` (uppercase), `PERIOD_START`
  (UTC), `RAIN_TOTAL`, `WIND_MAX`, `WIND_MAX_TIME`, `WIND_SUM` and
  `WIND_SAMPLE_COUNT`. Only observed periods are recorded. Divide the sum
  by a positive count for a sample mean.
* Current sensor and station weather responses include latest mph
  `WIND_SPEED`, `WIND_TIME`, direction in degrees (`WIND_DIRECTION`),
  `WIND_MAX_HOUR`, `WIND_MAX_DAY`, `WIND_MAX_WEEK`, `WIND_MAX_MONTH`,
  and the highest speed since collection began (`WIND_MAX`, first
  occurrence `WIND_MAX_TIME`). Times for these wind fields are UTC.
  `WIND_GUST` is reserved and null pending a verified gust field.
  Calm is 0. A period without a wind sample has a null maximum.
  For rain-capable sensors, elapsed periods display zero rainfall even
  during an outage. This does not establish that conditions were dry.

### Interpretation and storage

Local calendar periods use the hub timezone and Monday-start weeks.
Offset-free decoder times are local. Supply offsets to disambiguate a
repeated fall-back hour. Missing or unparseable times use receipt time,
so replay detection then has limited accuracy. Rain, speed and direction
each accept the first valid measurement per timestamp, ignoring older
values and same-time retransmissions even if sequence numbers differ.
Split packets retain the latest values of omitted measurements.

Negative rain and speed are ignored. A decreasing rain counter establishes
a fresh baseline with null change. Battery replacement cannot be inferred
reliably from battery health alone. No model-specific wrap limit is assumed.
A positive difference spanning a gap is credited to the later observation.
The exact time of rainfall within the gap is unknown.

Back up the stopped service's database (including any WAL sidecars) and
binary before upgrading. The transactional schema migration retains sensor
IDs and settings, seeds dated rain summaries and leaves prior raw history
unknown. Weather and configured rows survive cleanup. Only inactive,
unconfigured, weather-free discoveries expire after one hour.
Raw history is retained indefinitely by default. Set
`WEATHER_RETENTION_DAYS` to an integer from 1 through 36500 to purge older
raw observations on startup and every two hours. Summaries are retained.
Monitor available storage on the Pi.

### Measurement freshness and cleanup

Schema version 2 keeps freshness cutoffs in a private table. The original
`TIME` string remains the latest overall report. A delayed temperature or
humidity report can advance that measurement independently without moving
`TIME` backwards. Each accepts only a strictly newer timestamp.

When a legacy row has wind speed but no wind timestamp, its stored `TIME`
at migration becomes a fixed lower bound for incoming wind timestamps.
If `TIME` is missing or invalid, the migration instant is the bound.
This deliberately skips some potentially valid late samples. The previous
speed remains visible. No wind history, maximum or `WIND_TIME` is inferred.
Only the first strictly newer wind observation starts normal tracking.
Existing temperature and humidity values without individual timestamps use
the same conservative rule, excluding legacy missing-value sentinels.

Cleanup interprets offset-free decoder times in the hub timezone, respects
explicit offsets and compares instants against one elapsed hour. For cleanup
and migration, ambiguous local times use the later occurrence. Unparseable
times are skipped during cleanup. Keep the hub timezone consistent.

### Sizing raw history

At one accepted observation every 18 seconds, each weather sensor adds
4,800 rows per day or 1.75 million per year. A synthetic SQLite sample
suggests roughly 250–285 MB per year per sensor for raw rows and indexes
alone. Allow extra space for summaries, other tables, the WAL and backups.
Inactive weather sensors still contribute if they keep transmitting.

For a 30-day window, set `Environment=WEATHER_RETENTION_DAYS=30` in the
service's `[Service]` environment. This targets roughly 144,000 raw rows
per sensor at that rate, plus observations between cleanup runs. Back up
first. Enabling a limit removes older raw observations at startup and on
scheduled cleanup, including existing history. SQLite may reuse freed pages
without reducing file size. Leaving the variable unset retains all history.

### Calendar wind peaks (1.3.0)

Current sensor and station responses include WIND_MAX_YEAR in mph. This
is the maximum recorded since January 1 in the hub timezone, null until
the first wind report of that year. A measured zero is retained.

GET /sensor/{id}/statistics?period=year returns newest-first YEAR rows
for years with wind samples. The hub combines retained MONTH summaries,
including those recorded by 1.2.0, without needing raw history or a new
database migration. WIND_MAX_TIME is the first occurrence of the peak.
WIND_SUM and WIND_SAMPLE_COUNT describe the observed samples. RAIN_TOTAL
is null for this wind-only view. Missing observations are never inferred.

DAY and YEAR rows include PERIOD_LABEL (YYYY-MM-DD or YYYY in hub time).
PERIOD_START and WIND_MAX_TIME stay UTC. The same start, end, offset and
500-row limit apply to the resulting annual periods.
