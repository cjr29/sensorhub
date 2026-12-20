package main

import (
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"
)

func fixture(t *testing.T) string {
	t.Helper()
	old, l := db, logger
	path := t.TempDir() + "/weather.db"
	var err error
	db, err = initDB(path)
	if err != nil {
		t.Fatal(err)
	}
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Cleanup(func() { db.Close(); db, logger = old, l })
	return path
}
func report(at, fields string) {
	onMessage(nil, testSensorMessage{topic: "sensorhub/weather/sensors/100", payload: []byte(fmt.Sprintf(`{"id":100,"model":"Acurite-5n1","time":"%s",%s}`, at, fields))})
}
func TestDelayedCounter(t *testing.T) {
	fixture(t)
	for _, p := range []struct {
		minute int
		rain   float64
	}{{0, 2.50}, {15, 2.75}, {0, 2.50}, {20, 3.00}} {
		report(fmt.Sprintf("2026-12-10T12:%02d:00Z", p.minute), fmt.Sprintf(`"rain_in":%f`, p.rain))
	}
	var total float64
	if err := db.QueryRow("SELECT RAIN_HOUR FROM SENSORS").Scan(&total); err != nil || total != 0.5 {
		t.Fatalf("hour=%v want 0.50 (%v)", total, err)
	}
}

func checkSQL(t *testing.T, query string, want ...any) {
	t.Helper()
	values := make([]any, len(want))
	ptrs := make([]any, len(want))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := db.QueryRow(query).Scan(ptrs...); err != nil {
		t.Fatal(query, err)
	}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("%s: got %#v want %#v", query, values, want)
	}
}

func TestBaseTopicReplay(t *testing.T) {
	fixture(t)
	send := func(body string) {
		onMessage(nil, testSensorMessage{topic: "sensorhub/weather/sensors", payload: []byte(body)})
	}
	for _, sample := range []struct {
		at, fields string
		repeats    int
	}{
		{"09:10:00", `"message_type":49,"wind_dir_deg":270,"rain_in":4.25`, 3},
		{"09:10:18", `"message_type":56,"temperature_F":31.5,"humidity":82`, 1},
		{"09:10:54", `"message_type":56,"temperature_F":31.5,"humidity":82`, 3},
	} {
		for seq := 0; seq < sample.repeats; seq++ {
			send(fmt.Sprintf(`{"time":"2025-04-02 %s","id":100,"model":"Acurite-5n1","channel":"A","sequence_num":%d,"wind_avg_mi_h":0,"battery_ok":1,"mic":"CHECKSUM",%s}`, sample.at, seq, sample.fields))
		}
	}
	checkSQL(t, "SELECT WIND_SPEED,WIND_MAX,WIND_GUST,WIND_DIRECTION,RAIN_IN,TEMPERATURE,HUMIDITY FROM SENSORS", int64(0), int64(0), nil, int64(270), 4.25, 31.5, int64(82))
	checkSQL(t, "SELECT count(*),count(WIND_DIRECTION),count(RAIN_COUNTER) FROM WEATHER_READINGS", int64(3), int64(1), int64(1))
	checkSQL(t, "SELECT WIND_SAMPLE_COUNT,WIND_SUM FROM WEATHER_STATISTICS WHERE PERIOD_TYPE='DAY'", int64(3), 0.0)
	send(`{"id":1,"model":"Acurite-Tower","channel":"C","temperature_F":45.5,"humidity":46,"battery_ok":1}`)
	send(`{"id":2,"model":"LaCrosse-TX141Bv3","channel":1,"temperature_F":32.5,"battery_ok":1}`)
	send(`{"id":3,"model":"AmbientWeather-TX8300","channel":0,"temperature_F":72.5,"battery":2}`)
	checkSQL(t, "SELECT count(*),sum(TEMPERATURE),max(HUMIDITY) FROM SENSORS WHERE WIND_SPEED IS NULL AND RAIN_IN IS NULL", int64(3), 150.5, int64(46))
}

func TestRestartCleanupAndLateRain(t *testing.T) {
	path := fixture(t)
	t.Setenv("WEATHER_RETENTION_DAYS", "1")
	report("2020-01-05 23:00:00", `"rain_in":2,"wind_speed":8`)
	report("2020-01-05 23:10:00", `"rain_in":2.25,"wind_speed":6`)
	report("2020-01-06 00:01:00", `"wind_speed":3`)
	report("2020-01-05 23:15:00", `"rain_in":2.5,"wind_speed":90`)
	checkSQL(t, "SELECT RAIN_TOTAL,WIND_MAX FROM WEATHER_STATISTICS WHERE PERIOD_TYPE='DAY' ORDER BY PERIOD_START LIMIT 1", 0.5, 8.0)
	if _, err := deleteExpiredSensors(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, "SELECT count(*) FROM WEATHER_READINGS", int64(0))
	if _, err := db.Exec("UPDATE SENSORS SET SENSORNAME='Deck',ACTIVE=1,LOCATION='Outside',DESCRIPTION='Test'"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	reopened, err := initDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db = reopened
	report("2020-01-07 12:00:00", `"rain_in":-2,"wind_speed":-1`)
	report("2020-01-07 12:01:00", `"rain_in":2.75,"wind_speed":2`)
	checkSQL(t, "SELECT SENSORNAME,LOCATION,DESCRIPTION,ACTIVE,RAIN_WEEK,RAIN_MONTH,WIND_MAX_HOUR,WIND_MAX_WEEK,WIND_MAX_MONTH,WIND_MAX FROM SENSORS", "Deck", "Outside", "Test", int64(1), 0.25, 0.75, int64(2), int64(3), int64(8), int64(8))
	report("2020-02-01 00:01:00", `"rain_in":0,"wind_speed":0`)
	checkSQL(t, "SELECT RAIN_MONTH,RAIN_CHANGE,WIND_MAX_MONTH,WIND_MAX FROM SENSORS", int64(0), nil, int64(0), int64(8))
}

func TestIdentityAndRollback(t *testing.T) {
	fixture(t)
	for _, pair := range []string{"XA", "XB", "YA"} {
		if err := storeReport(pair[:1], 1, SensorPayload{"model": "m", "channel": pair[1:], "rain_in": 2}); err != nil {
			t.Fatal(err)
		}
	}
	checkSQL(t, "SELECT count(*) FROM SENSORS", int64(3))
	if _, err := db.Exec("CREATE TRIGGER fail BEFORE INSERT ON WEATHER_STATISTICS BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
		t.Fatal(err)
	}
	report("2020-01-01 00:00:00", `"rain_in":1`)
	checkSQL(t, "SELECT count(*) FROM SENSORS", int64(3))
	checkSQL(t, "SELECT count(*) FROM WEATHER_READINGS", int64(3))
}

func TestDSTPeriods(t *testing.T) {
	old := time.Local
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	time.Local = zone
	defer func() { time.Local = old }()
	for _, raw := range []string{"2025-11-02T01:15:00-04:00", "2025-03-09T01:15:00-05:00"} {
		at, _ := time.Parse(time.RFC3339, raw)
		a, b := periodStarts(at), periodStarts(at.Add(time.Hour))
		if b[0].Sub(a[0]) != time.Hour || !a[1].Equal(b[1]) || a[2].Weekday() != time.Monday {
			t.Fatal(a, b)
		}
	}
}
