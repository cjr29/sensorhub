package main

import (
	"database/sql"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFreshDiscoveryCleanup(t *testing.T) {
	fixture(t)
	now := time.Now()
	local := now.Format(time.DateTime)
	report(local, `"temperature_F":52`)
	// Include rows with legacy local, explicit UTC and invalid timestamps.
	for i, raw := range []string{local, stamp(now), now.Add(-3 * time.Hour).Format(time.DateTime), stamp(now.Add(-3 * time.Hour)), "invalid"} {
		if _, err := db.Exec("INSERT INTO SENSORS(ID,TIME,SENSORNAME,ACTIVE) VALUES(?,?,'UNKNOWN',0)", i+2, raw); err != nil {
			t.Fatal(err)
		}
	}
	n, err := deleteExpiredSensors(t.Context(), db)
	if err != nil || n != 2 {
		t.Fatalf("expired %d, want 2: %v", n, err)
	}
	checkSQL(t, "SELECT count(*) FROM SENSORS WHERE ID IN (1,2,3,6)", int64(4))
	report(local, `"humidity":60`)
	checkSQL(t, "SELECT TIME FROM SENSORS WHERE ID=1", local)
}

func TestMigratedWindCutoff(t *testing.T) {
	path := t.TempDir() + "/old.db"
	station, err := getHostname()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE SENSORS (ID INTEGER PRIMARY KEY AUTOINCREMENT,TIME TEXT,SENSORID INTEGER,MODEL TEXT,CHANNEL TEXT,BATTERY INTEGER,TEMPERATURE NUMERIC,HUMIDITY NUMERIC,WIND_SPEED NUMERIC,RAIN_IN NUMERIC,RAIN_CHANGE NUMERIC,RAIN_HOUR NUMERIC,RAIN_DAY NUMERIC,RAIN_WEEK NUMERIC,RAIN_MONTH NUMERIC,RAIN_TIME TEXT,SENSORNAME TEXT,STATION TEXT,LOCATION TEXT,DESCRIPTION TEXT,ACTIVE INTEGER);
 INSERT INTO SENSORS(ID,STATION,SENSORID,MODEL,TIME,WIND_SPEED,SENSORNAME,LOCATION,DESCRIPTION,ACTIVE) VALUES(13,?,100,'Acurite-5n1','2026-01-01 12:00:00',9,'Deck','West','Test',1)`, station)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	fixture(t)
	migrated, err := initDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = migrated
	report("2026-01-01 11:59:00", `"wind_speed":99`)
	report("2026-01-01 12:00:00", `"wind_speed":90`)
	checkSQL(t, "SELECT ID,SENSORNAME,LOCATION,DESCRIPTION,ACTIVE,WIND_SPEED,WIND_TIME,WIND_MAX FROM SENSORS", int64(13), "Deck", "West", "Test", int64(1), int64(9), nil, nil)
	checkSQL(t, "SELECT count(*) FROM WEATHER_READINGS", int64(0))
	r := chi.NewRouter()
	registerWeather(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/sensor/13/weather", nil))
	var row map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &row) != nil || row["TIME"] != "2026-01-01 12:00:00" || row["WIND_SPEED"] != 9.0 {
		t.Fatal(w.Body.String())
	}
	for _, name := range []string{"WIND_MAX", "WIND_TIME"} {
		if v, ok := row[name]; !ok || v != nil {
			t.Fatal(name, v)
		}
	}
	if _, exists := row["WIND_AFTER"]; exists {
		t.Fatal("private migration cutoff exposed")
	}
	report("2026-01-01 13:00:00", `"rain_in":2`)
	if err = ensureTable(db); err != nil {
		t.Fatal(err)
	}
	report("2026-01-01 12:01:00", `"wind_speed":4`)
	checkSQL(t, "SELECT TIME,WIND_SPEED,WIND_MAX FROM SENSORS", "2026-01-01 13:00:00", int64(4), int64(4))
}

func TestIndependentSplitMeasurements(t *testing.T) {
	path := fixture(t)
	report("2026-01-01 11:00:00", `"temperature_F":50,"humidity":40`)
	report("2026-01-01 12:00:00", `"rain_in":2,"battery_ok":1`)
	report("2026-01-01 11:59:00", `"temperature_F":55,"battery_ok":0`)
	db.Close()
	reopened, err := initDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db = reopened
	report("2026-01-01 11:58:00", `"temperature_F":44,"humidity":60`)
	report("2026-01-01 11:57:00", `"humidity":10`)
	checkSQL(t, "SELECT TIME,TEMPERATURE,HUMIDITY,RAIN_IN,BATTERY FROM SENSORS", "2026-01-01 12:00:00", int64(55), int64(60), int64(2), int64(1))
}

func TestAmbiguousExpiryTime(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = zone
	defer func() { time.Local = old }()
	for raw, want := range map[string]int{"2025-11-02 01:30:00": 6, "2025-11-02T01:30:00-04:00": 5, "2025-11-02T01:30:00-05:00": 6} {
		if at, ok := latestPossibleTime(raw); !ok || at.UTC().Hour() != want {
			t.Error(raw, at)
		}
	}
}

func TestUpgradeVersionOne(t *testing.T) {
	fixture(t)
	if _, err := db.Exec(`INSERT INTO SENSORS(ID,TIME,STATION,MODEL,SENSORID,TEMPERATURE,HUMIDITY,WIND_SPEED) VALUES(21,'2026-02-01T12:00:00Z','Example','m',1,55,71,9); PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	if err := ensureTable(db); err != nil {
		t.Fatal(err)
	}
	if err := storeReport("Example", 1, SensorPayload{"model": "m", "time": "2026-02-01T11:59:00Z", "temperature_F": 20, "humidity": 88, "wind_speed": 99}); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, "SELECT TEMPERATURE,HUMIDITY,WIND_SPEED,WIND_MAX FROM SENSORS WHERE ID=21", int64(55), int64(71), int64(9), nil)
}
