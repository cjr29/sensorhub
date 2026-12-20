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
		get(path, 200, `"WIND_SPEED":0`, `"WIND_GUST":null`, `"WIND_DIRECTION":90`, `"WIND_MAX":7`, `"WIND_MAX_MONTH":null`, `"RAIN_DAY":0`, `"RAIN_MONTH":0`, `"RAIN_IN":3.5`)
	}
	get("/sensor/1/history?start=2025-01-01T00:00:00Z&end=2025-02-01T00:00:00Z", 200, `"RAIN_CHANGE":0.5`, `"WIND_DIRECTION":90`)
	get("/sensor/1/history?offset=2", 200, "[]")
	get("/sensor/1/statistics?period=week", 200, `"WIND_SAMPLE_COUNT":2`, `"WIND_SUM":7`, `"RAIN_TOTAL":0.5`)
	get("/sensor/1/statistics?period=bad", 400)
	get("/sensor/1/history?start=no", 400)
}
