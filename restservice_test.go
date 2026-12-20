package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestLoadRESTSecurityConfig(t *testing.T) {
	t.Setenv("REST_TLS_CERT", "")
	t.Setenv("REST_TLS_KEY", "")
	t.Setenv("REST_BEARER_TOKEN", "")
	config, err := loadRESTSecurityConfig()
	if err != nil {
		t.Fatalf("legacy mode config returned an error: %v", err)
	}
	if config.token != "" {
		t.Fatal("legacy mode unexpectedly enabled a token")
	}

	t.Setenv("REST_TLS_CERT", "server.crt")
	if _, err := loadRESTSecurityConfig(); err == nil {
		t.Fatal("partial secure configuration was accepted")
	}

	t.Setenv("REST_TLS_KEY", "server.key")
	t.Setenv("REST_BEARER_TOKEN", strings.Repeat("x", 31))
	if _, err := loadRESTSecurityConfig(); err == nil {
		t.Fatal("short bearer token was accepted")
	}

	t.Setenv("REST_BEARER_TOKEN", strings.Repeat("x", 32))
	config, err = loadRESTSecurityConfig()
	if err != nil {
		t.Fatalf("complete secure configuration returned an error: %v", err)
	}
	if config.certFile != "server.crt" || config.keyFile != "server.key" {
		t.Fatalf("unexpected TLS files in config: %+v", config)
	}
}

func TestBearerTokenAuth(t *testing.T) {
	const token = "test-token-long-enough-for-authentication"
	handler := bearerTokenAuth(token)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name   string
		header string
		status int
	}{
		{name: "missing token", status: http.StatusUnauthorized},
		{name: "wrong token", header: "Bearer wrong", status: http.StatusUnauthorized},
		{name: "wrong scheme", header: "Basic " + token, status: http.StatusUnauthorized},
		{name: "valid token", header: "Bearer " + token, status: http.StatusNoContent},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/sensors", nil)
			if test.header != "" {
				request.Header.Set("Authorization", test.header)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := securityHeaders(true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))

	for header, want := range map[string]string{
		"Cache-Control":             "no-store",
		"X-Content-Type-Options":    "nosniff",
		"Referrer-Policy":           "no-referrer",
		"Strict-Transport-Security": "max-age=31536000",
	} {
		if got := response.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestWiFiSetupPage(t *testing.T) {
	response := httptest.NewRecorder()
	handleWiFiSetupPage(response, httptest.NewRequest(http.MethodGet, "/", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if got := response.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", got)
	}
	for _, want := range []string{"/ssids", "/connect-ssid", "Wi-Fi Setup"} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("setup page does not contain %q", want)
		}
	}
}

func TestDecodeJSONBodyRejectsOversizedAndTrailingData(t *testing.T) {
	for _, body := range []string{
		`{"ok":true} {"extra":true}`,
		`{"value":"` + strings.Repeat("x", maxRESTRequestBody) + `"}`,
	} {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		response := httptest.NewRecorder()
		var value map[string]any
		if err := decodeJSONBody(response, request, &value); err == nil {
			t.Fatal("invalid request body was accepted")
		}
	}
}

func TestHandleGetStationWeatherReturnsRainWindAndNulls(t *testing.T) {
	previous := weatherNow
	weatherNow = func() time.Time { return time.Date(2026, 12, 10, 13, 40, 0, 0, time.UTC) }
	defer func() { weatherNow = previous }()
	oldDB := db
	testDB, err := sql.Open("sqlite", t.TempDir()+"/weather.db")
	if err != nil {
		t.Fatal(err)
	}
	defer testDB.Close()
	if err := ensureTable(testDB); err != nil {
		t.Fatal(err)
	}
	_, err = testDB.Exec(`INSERT INTO SENSORS
		(SENSORID, MODEL, TIME, SENSORNAME, STATION, RAIN_TIME, WIND_SPEED, RAIN_IN, RAIN_CHANGE,
		 RAIN_HOUR, RAIN_DAY, RAIN_WEEK, RAIN_MONTH)
		VALUES (123, 'Acurite-5n1', '2026-12-10T13:45:00Z', 'Deck', 'Home',
		        '2026-12-10T13:40:00Z', 4.2, 0.37, 0.02, 0.06, 0.18, 0.37, 0.37)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = testDB.Exec(`INSERT INTO SENSORS (SENSORID, MODEL, TIME, SENSORNAME, STATION)
		VALUES (124, 'temperature', '2026-12-10T13:40:00Z', 'Attic', 'Home')`)
	if err != nil {
		t.Fatal(err)
	}
	db = testDB
	defer func() { db = oldDB }()

	router := chi.NewRouter()
	router.Get("/station/{station}/weather", handleGetStationWeather)
	request := httptest.NewRequest(http.MethodGet, "/station/Home/weather", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result struct {
		Station string `json:"STATION"`
		Sensors []struct {
			SensorID   int             `json:"SENSORID"`
			RainTime   json.RawMessage `json:"RAIN_TIME"`
			WindSpeed  json.RawMessage `json:"WIND_SPEED"`
			RainIn     json.RawMessage `json:"RAIN_IN"`
			RainChange json.RawMessage `json:"RAIN_CHANGE"`
			RainHour   json.RawMessage `json:"RAIN_HOUR"`
		} `json:"SENSORS"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Station != "Home" || len(result.Sensors) != 2 {
		t.Fatalf("unexpected station weather response: %+v", result)
	}
	if result.Sensors[0].SensorID != 123 ||
		string(result.Sensors[0].RainTime) != `"2026-12-10T13:40:00Z"` ||
		string(result.Sensors[0].WindSpeed) != "4.2" ||
		string(result.Sensors[0].RainIn) != "0.37" ||
		string(result.Sensors[0].RainChange) != "0.02" ||
		string(result.Sensors[0].RainHour) != "0.06" {
		t.Fatalf("unexpected reported weather values: %+v", result.Sensors[0])
	}
	if result.Sensors[1].SensorID != 124 ||
		string(result.Sensors[1].RainTime) != "null" ||
		string(result.Sensors[1].WindSpeed) != "null" ||
		string(result.Sensors[1].RainIn) != "null" ||
		string(result.Sensors[1].RainChange) != "null" ||
		string(result.Sensors[1].RainHour) != "null" {
		t.Fatalf("missing weather values should serialize as JSON null: %+v", result.Sensors[1])
	}
}
