# Sensor Hub 1.2.0 Go validation

Base commit 4760e13. Go 1.26.3 on Linux, temporary SQLite databases only.

| Check | Outcome |
| --- | --- |
| Delayed-counter regression through onMessage | Reproduced 0.75 in on baseline after fixing the slog vet error. Now 0.50 in |
| go test -count=1 ./... | Passed with TZ set to UTC, America/New_York and Asia/Kolkata |
| go test -race -count=1 ./... and go vet ./... | Passed |
| Native go build | Passed |
| Linux CGO_ENABLED=0 GOARCH=arm GOARM=6 and GOARCH=arm64 | Both builds passed. Verified static ELF architectures and Go build metadata |
| Local MQTT to HTTP | Passed in a scratch harness using Mochi MQTT 2.7.9 on loopback, processSensorData, temporary SQLite and an httptest server with registerWeather. Two synthetic base-topic messages with counters 1 and 1.25 and speeds 0 and 5 yielded RAIN_CHANGE 0.25 and WIND_MAX 5 on GET /sensor/1/weather |

The anonymized replay uses the observed packet shapes and repetition
pattern for AcuRite types 49 and 56. Seven packets produce three wind
samples, one counter observation, a retained direction, zero speed and
null gust. Changing rain, nonzero wind, resets, delayed packets and
calendar transitions use synthetic data. Tests also cover legacy sensors,
migration and settings, reopening the file, retention, outages, transaction
rollback, separate stations and channels, REST nulls and time filtering.

No production database, SDR hardware, Pi, Node-RED or iOS client was used.
Cross-compilation does not establish runtime behavior on either Pi.
Before deployment check storage growth, backup/restore, service startup,
local timezone and reboot persistence on a test hub. Verify changing
counters, nonzero speeds, any gust field and any documented rollover
limit against device evidence.
