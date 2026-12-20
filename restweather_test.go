package main

import (
	"github.com/go-chi/chi/v5"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWeatherHTTP(t *testing.T) {
	fixture(t)
	old := weatherNow
	defer func() { weatherNow = old }()
	weatherNow = func() time.Time { return time.Date(2025, 2, 1, 12, 0, 0, 0, time.Local) }
	report("2025-01-10 12:01:00", `"rain_in":3,"wind_avg_mi_h":7,"wind_dir_deg":90`)
	report("2025-01-10 12:05:00", `"rain_in":3.5,"wind_avg_mi_h":0`)
	station, err := getHostname()
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	registerWeather(r)
	r.Get("/sensors", handleGetSensors)
	r.Get("/sensor/{id}", handleGetSensorID)
	get := func(url string, code int, fields ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != code {
			t.Fatalf("%s: %d %s", url, w.Code, w.Body.String())
		}
		for _, field := range fields {
			if !strings.Contains(w.Body.String(), field) {
				t.Errorf("%s missing %s: %s", url, field, w.Body.String())
			}
		}
	}
	for _, path := range []string{"/sensor/1", "/sensors", "/sensor/1/weather", "/station/" + station + "/weather"} {
		get(path, 200, `"WIND_SPEED":0`, `"WIND_GUST":null`, `"WIND_DIRECTION":90`, `"WIND_MAX":7`, `"WIND_MAX_MONTH":null`, `"WIND_MAX_YEAR":7`, `"RAIN_DAY":0`, `"RAIN_MONTH":0`, `"RAIN_IN":3.5`)
	}
	get("/sensor/1/history?start=2025-01-01T00:00:00Z&end=2025-02-01T00:00:00Z", 200, `"RAIN_CHANGE":0.5`, `"WIND_DIRECTION":90`)
	get("/sensor/1/history?offset=2", 200, "[]")
	get("/sensor/1/statistics?period=week", 200, `"WIND_SAMPLE_COUNT":2`, `"WIND_SUM":7`, `"RAIN_TOTAL":0.5`)
	get("/sensor/1/statistics?period=bad", 400)
	get("/sensor/1/history?start=no", 400)
}

func TestWindYears(t *testing.T) {
	fixture(t)
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = time.FixedZone("UTC+9", 9*3600)
	oldClock := weatherNow
	defer func() { weatherNow = oldClock }()
	report("2024-01-02 09:00:00", `"wind_avg_mi_h":12`)
	report("2024-12-31 23:59:59", `"wind_avg_mi_h":12`)
	report("2025-01-01 00:00:01", `"wind_avg_mi_h":0`)
	if _, err := db.Exec("DELETE FROM WEATHER_READINGS"); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	registerWeather(r)
	for year, expected := range map[int]string{2024: "12", 2025: "0", 2026: "null"} {
		weatherNow = func() time.Time { return time.Date(year, 12, 31, 23, 59, 59, 0, time.Local) }
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/sensor/1/weather", nil))
		if !strings.Contains(w.Body.String(), `"WIND_MAX_YEAR":`+expected) {
			t.Fatalf("year %d: %s", year, w.Body.String())
		}
	}
	for _, test := range []struct {
		query  string
		want   []string
		absent string
	}{
		{"year", []string{`"PERIOD_LABEL":"2025"`, `"WIND_MAX":0`, `"WIND_MAX_TIME":"2024-01-02T00:00:00.000000000Z"`, `"WIND_SAMPLE_COUNT":2`, `"WIND_SUM":24`}, "no-match"},
		{"year&offset=1", []string{`"PERIOD_LABEL":"2024"`}, `"PERIOD_LABEL":"2025"`},
		{"year&start=2024-12-31T15:00:00Z", []string{`"PERIOD_LABEL":"2025"`}, `"PERIOD_LABEL":"2024"`},
		{"year&end=2024-12-31T15:00:00Z", []string{`"PERIOD_LABEL":"2024"`}, `"PERIOD_LABEL":"2025"`},
		{"day", []string{`"PERIOD_LABEL":"2025-01-01"`}, "no-match"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/sensor/1/statistics?period="+test.query, nil))
		for _, want := range test.want {
			if w.Code != 200 || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), test.absent) {
				t.Fatalf("%s: %s", test.query, w.Body.String())
			}
		}
	}
}
