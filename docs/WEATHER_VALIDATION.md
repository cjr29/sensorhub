# Sensor Hub 1.2.0 Go validation

## Linux baseline and cross-builds

Base commit 4760e13. Go 1.26.3 on Linux, temporary SQLite databases only.

| Check | Outcome |
| --- | --- |
| Delayed-counter regression through onMessage | Reproduced 0.75 in on baseline after fixing the slog vet error. Now 0.50 in |
| go test -count=1 ./... | Passed with TZ set to UTC, America/New_York and Asia/Kolkata |
| go test -race -count=1 ./... and go vet ./... | Passed |
| Native go build | Passed |
| Linux CGO_ENABLED=0 GOARCH=arm GOARM=6 and GOARCH=arm64 | Both builds passed. Verified static ELF architectures and Go build metadata |
| Local MQTT to HTTP | Passed in a scratch harness using Mochi MQTT 2.7.9 on loopback, processSensorData, temporary SQLite and an httptest server with registerWeather. Two synthetic base-topic messages with counters 1 and 1.25 and speeds 0 and 5 yielded RAIN_CHANGE 0.25 and WIND_MAX 5 on GET /sensor/{id}/weather |

The anonymized replay uses the observed packet shapes and repetition
pattern for AcuRite types 49 and 56. Seven packets produce three wind
samples, one counter observation, a retained direction, zero speed and
null gust. Changing rain, nonzero wind, resets, delayed packets and
calendar transitions use synthetic data. Tests also cover legacy sensors,
migration and settings, reopening the file, retention, outages, transaction
rollback, separate stations and channels, REST nulls and time filtering.

The baseline tests used no production database, SDR hardware, Pi or clients.
Cross-compilation does not establish runtime behavior on either Pi.
Before deployment check storage growth, backup/restore, service startup,
local timezone and reboot persistence on a test hub. Verify changing
counters, nonzero speeds, any gust field and any documented rollover
limit against device evidence.

## Release review follow-up to 5189fbd

Reproduced all three failures through onMessage and temporary SQLite before
the fix. Repeated every build and test in the table above after the fix,
including the loopback MQTT to HTTP smoke test. All passed.

* Cleanup in New York now retains both new and legacy local-time discoveries
  and fresh UTC rows. It removes old rows in either format. Tests include
  invalid times, explicit offsets and the repeated fall-back hour.
* The 4760e13 schema retained the database ID, configuration and 9 mph after a delayed
  99 mph and same-time 90 mph replay. GET /sensor/{id}/weather kept the original
  TIME string and null WIND_TIME and WIND_MAX. A newer 4 mph sample started
  tracking even after a later rain-only report. Schema versions 0 and 1 and
  repeated initialization were exercised.
* Across reopen, split reports yielded 55°F and 60% humidity while retaining
  noon TIME, rain and battery. Older field values were ignored.
* Two in-memory SQLite runs with 100,000 synthetic rows and both raw indexes
  used 3,500 and 3,955 pages of 4,096 bytes for wind-only and combined reports
  respectively. The sizing estimate is an extrapolation, not a Pi benchmark.
  No retention setting changed. These checks used synthetic data.

## Isolated ARMv6 hardware validation

The harness ran Sensor Hub code from `f33b7ff893916b6f68bb7ade541715b3668b59b7`
on physical ARMv6 hardware running 32-bit Raspbian 12. It used a separate
SQLite database and loopback HTTP. It subscribed read-only to live SDR
traffic over MQTT and published no messages.

| Final three-minute run | Result |
| --- | --- |
| Traffic | 150 packets overall, including 27 AcuRite 5-in-1 packets (12 type 49 and 15 type 56) |
| Duplicate handling | 18 repeat transmissions and nine distinct stored weather readings |
| Split messages | Wind direction persisted through all 15 type 56 packets |
| Wind and rain | Calm wind and null gust. Four rain reports carried the same counter, yielding three zero changes |
| Consistency | Hourly, daily, weekly and monthly statistics matched stored history |
| Handler errors | Zero |

The iOS simulator running `1ae88458d089fddbe5a829c651340d5e03db1011`
read eight sensors and preserved weather values. Both Node-RED fixture
handlers at `9ccef5647ab285d779172e332639ce387f8668d8` mapped copies
of the actual REST response and history using anonymized sensor names.

The reference service still returned HTTP 200. The test team removed the
temporary files and made no production changes.

### Remaining checks

Controlled replay covered nonzero wind and changing rain. The live run
observed neither condition and did not confirm physical counter rollover
or a sensor-reported gust. Physical ARM64 execution and deployment under
systemd remain unverified.
