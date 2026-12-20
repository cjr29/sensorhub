package main

import (
	"database/sql"
	"io"
	"log/slog"
	"math"
	"testing"
	"time"
)

func TestEnsureTableMigratesWeatherColumns(t *testing.T) {
	testDB, err := sql.Open("sqlite", t.TempDir()+"/weather.db")
	if err != nil {
		t.Fatal(err)
	}
	defer testDB.Close()

	_, err = testDB.Exec(`CREATE TABLE SENSORS (
		ID INTEGER PRIMARY KEY AUTOINCREMENT, TIME TEXT, SENSORID INTEGER, MODEL TEXT,
		CHANNEL TEXT, BATTERY INTEGER, TEMPERATURE NUMERIC, HUMIDITY NUMERIC,
		SENSORNAME TEXT, STATION TEXT, LOCATION TEXT, DESCRIPTION TEXT, ACTIVE INTEGER
	)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(`INSERT INTO SENSORS (SENSORID, MODEL, STATION) VALUES (7, 'legacy', 'Home')`); err != nil {
		t.Fatal(err)
	}
	if err := ensureTable(testDB); err != nil {
		t.Fatalf("ensureTable failed to migrate existing table: %v", err)
	}

	rows, err := testDB.Query(`PRAGMA table_info(SENSORS)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	for _, column := range []string{
		"WIND_SPEED", "RAIN_IN", "RAIN_CHANGE", "RAIN_HOUR", "RAIN_DAY",
		"RAIN_WEEK", "RAIN_MONTH", "RAIN_TIME",
	} {
		if !columns[column] {
			t.Errorf("missing migrated column %q", column)
		}
	}
	var sensorID int
	var windSpeed, rainIn sql.NullFloat64
	if err := testDB.QueryRow(`SELECT SENSORID, WIND_SPEED, RAIN_IN FROM SENSORS`).Scan(&sensorID, &windSpeed, &rainIn); err != nil {
		t.Fatal(err)
	}
	if sensorID != 7 || windSpeed.Valid || rainIn.Valid {
		t.Fatalf("legacy data was not preserved with missing weather values null: id=%d wind=%+v rain=%+v", sensorID, windSpeed, rainIn)
	}
}

func TestCalculateRainfallTotalsAndCounterReset(t *testing.T) {
	firstTime := time.Date(2026, 12, 10, 12, 15, 0, 0, time.Local)
	state := rainfallState{
		amount: sql.NullFloat64{Float64: 10, Valid: true},
		hour:   sql.NullFloat64{Float64: 0.1, Valid: true},
		day:    sql.NullFloat64{Float64: 0.4, Valid: true},
		week:   sql.NullFloat64{Float64: 0.6, Valid: true},
		month:  sql.NullFloat64{Float64: 1.2, Valid: true},
		time:   sql.NullString{String: firstTime.Format(time.RFC3339), Valid: true},
	}

	next := calculateRainfall(state, 10.25, firstTime.Add(30*time.Minute))
	if !rainValueNear(next.changed, 0.25) || !floatValueNear(next.hour, 0.35) ||
		!floatValueNear(next.day, 0.65) || !floatValueNear(next.week, 0.85) ||
		!floatValueNear(next.month, 1.45) {
		t.Fatalf("unexpected rainfall increment: %+v", next)
	}

	nextDay := calculateRainfall(rainfallState{
		amount: sql.NullFloat64{Float64: 10.25, Valid: true},
		hour:   sql.NullFloat64{Float64: next.hour, Valid: true},
		day:    sql.NullFloat64{Float64: next.day, Valid: true},
		week:   sql.NullFloat64{Float64: next.week, Valid: true},
		month:  sql.NullFloat64{Float64: next.month, Valid: true},
		time:   sql.NullString{String: firstTime.Add(30 * time.Minute).Format(time.RFC3339), Valid: true},
	}, 10.4, firstTime.Add(24*time.Hour))
	if !rainValueNear(nextDay.changed, 0.15) || !floatValueNear(nextDay.hour, 0.15) ||
		!floatValueNear(nextDay.day, 0.15) || !floatValueNear(nextDay.week, 1.0) ||
		!floatValueNear(nextDay.month, 1.6) {
		t.Fatalf("unexpected rainfall totals at period boundary: %+v", nextDay)
	}

	reset := calculateRainfall(rainfallState{
		amount: sql.NullFloat64{Float64: 10.4, Valid: true},
		hour:   sql.NullFloat64{Float64: nextDay.hour, Valid: true},
		day:    sql.NullFloat64{Float64: nextDay.day, Valid: true},
		week:   sql.NullFloat64{Float64: nextDay.week, Valid: true},
		month:  sql.NullFloat64{Float64: nextDay.month, Valid: true},
		time:   sql.NullString{String: firstTime.Add(24 * time.Hour).Format(time.RFC3339), Valid: true},
	}, 0.2, firstTime.Add(24*time.Hour+time.Minute))
	if reset.changed.Valid || !floatValueNear(reset.hour, nextDay.hour) || !floatValueNear(reset.day, nextDay.day) {
		t.Fatalf("counter reset should establish baseline without adding rain: %+v", reset)
	}
}

func rainValueNear(got sql.NullFloat64, want float64) bool {
	return got.Valid && math.Abs(got.Float64-want) < 0.000001
}

func floatValueNear(got, want float64) bool {
	return math.Abs(got-want) < 0.000001
}

func TestPayloadWindSpeedUsesMilesPerHour(t *testing.T) {
	tests := []struct {
		name    string
		payload SensorPayload
		want    float64
	}{
		{name: "rtl 433 customary", payload: SensorPayload{"wind_speed_mi_h": float64(5)}, want: 5},
		{name: "kilometers per hour", payload: SensorPayload{"wind_avg_km_h": float64(16.09344)}, want: 10},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := payloadWindSpeed(test.payload)
			if !ok || math.Abs(got-test.want) > 0.0001 {
				t.Fatalf("payloadWindSpeed() = %v, %v; want %v, true", got, ok, test.want)
			}
		})
	}
}

func TestOnMessagePersistsWindAndRain(t *testing.T) {
	oldDB, oldLogger := db, logger
	testDB, err := sql.Open("sqlite", t.TempDir()+"/weather.db")
	if err != nil {
		t.Fatal(err)
	}
	defer testDB.Close()
	if err := ensureTable(testDB); err != nil {
		t.Fatal(err)
	}
	db = testDB
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	defer func() {
		db, logger = oldDB, oldLogger
	}()

	station, err := getHostname()
	if err != nil {
		t.Fatal(err)
	}
	onMessage(nil, testSensorMessage{
		topic:   "sensorhub/weather/sensors/100",
		payload: []byte(`{"id":100,"model":"Acurite-5n1","time":"2026-12-10T12:00:00Z","wind_speed_mi_h":3.5,"rain_in":2.5}`),
	})
	onMessage(nil, testSensorMessage{
		topic:   "sensorhub/weather/sensors/100",
		payload: []byte(`{"id":100,"model":"Acurite-5n1","time":"2026-12-10T12:15:00Z","wind_speed_mi_h":4.5,"rain_in":2.75}`),
	})
	onMessage(nil, testSensorMessage{
		topic:   "sensorhub/weather/sensors/101",
		payload: []byte(`{"id":101,"model":"temperature","time":"2026-12-10T12:15:00Z"}`),
	})

	var wind, rain, delta, hour, day sql.NullFloat64
	err = testDB.QueryRow(
		`SELECT WIND_SPEED, RAIN_IN, RAIN_CHANGE, RAIN_HOUR FROM SENSORS WHERE SENSORID = 100 AND STATION = ?`,
		station,
	).Scan(&wind, &rain, &delta, &hour)
	if err != nil {
		t.Fatal(err)
	}
	if !wind.Valid || wind.Float64 != 4.5 || !rain.Valid || rain.Float64 != 2.75 ||
		!delta.Valid || delta.Float64 != 0.25 || !hour.Valid || hour.Float64 != 0.25 {
		t.Fatalf("unexpected stored weather data: wind=%+v rain=%+v delta=%+v hour=%+v", wind, rain, delta, hour)
	}

	onMessage(nil, testSensorMessage{
		topic:   "sensorhub/weather/sensors/100",
		payload: []byte(`{"id":100,"model":"Acurite-5n1","time":"2026-12-10T13:01:00Z","wind_speed_mi_h":5}`),
	})
	if err := testDB.QueryRow(
		`SELECT WIND_SPEED, RAIN_IN, RAIN_CHANGE, RAIN_HOUR, RAIN_DAY
		   FROM SENSORS WHERE SENSORID = 100 AND STATION = ?`,
		station,
	).Scan(&wind, &rain, &delta, &hour, &day); err != nil {
		t.Fatal(err)
	}
	if !wind.Valid || wind.Float64 != 5 || !rain.Valid || rain.Float64 != 2.75 ||
		!delta.Valid || delta.Float64 != 0.25 || !hour.Valid || hour.Float64 != 0 ||
		!day.Valid || day.Float64 != 0.25 {
		t.Fatalf("no-rain report should preserve readings and roll over the hour total: wind=%+v rain=%+v delta=%+v hour=%+v day=%+v",
			wind, rain, delta, hour, day)
	}

	var missingWind, missingRain sql.NullFloat64
	if err := testDB.QueryRow(`SELECT WIND_SPEED, RAIN_IN FROM SENSORS WHERE SENSORID = 101`).Scan(&missingWind, &missingRain); err != nil {
		t.Fatal(err)
	}
	if missingWind.Valid || missingRain.Valid {
		t.Fatalf("unreported weather values must remain NULL: wind=%+v rain=%+v", missingWind, missingRain)
	}

}

type testSensorMessage struct {
	topic   string
	payload []byte
}

func (m testSensorMessage) Duplicate() bool   { return false }
func (m testSensorMessage) Qos() byte         { return 0 }
func (m testSensorMessage) Retained() bool    { return false }
func (m testSensorMessage) Topic() string     { return m.topic }
func (m testSensorMessage) MessageID() uint16 { return 0 }
func (m testSensorMessage) Payload() []byte   { return m.payload }
func (m testSensorMessage) Ack()              {}
