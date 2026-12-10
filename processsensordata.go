package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	_ "modernc.org/sqlite"
)

var (
	dbPath     = "/var/sensorhub/weather.db"
	macAddress string

	client mqtt.Client
)

type SensorPayload map[string]any

func processSensorData(ctx context.Context, wg *sync.WaitGroup, logger *slog.Logger) {
	defer wg.Done()
	var err error
	db, err = initDB(dbPath)
	// db, err = OpenOrCreateSQLite(dbPath)
	if err != nil {
		logger.Error(fmt.Sprintf("DB init failed: %v", err))
	}
	defer db.Close()

	opts := mqtt.NewClientOptions()
	opts.AddBroker(fmt.Sprintf("tcp://%s:%d", "localhost", 1883))
	opts.SetClientID("ProcessSensorData")
	opts.SetAutoReconnect(true)

	opts.OnConnect = func(c mqtt.Client) {
		logger.Debug("Connected to MQTT broker: subscribing")

		subscribeTopics := []string{
			"sensorhub/weather/sensors/#",
		}
		for _, t := range subscribeTopics {
			if token := c.Subscribe(t, 0, onMessage); token.Wait() && token.Error() != nil {
				logger.Debug(fmt.Sprintf("Subscribe failed for %q: %v", t, token.Error()))
			}
		}
	}

	opts.OnConnectionLost = func(c mqtt.Client, err error) {
		logger.Debug(fmt.Sprintf("MQTT connection lost: %v", err))
	}

	client = mqtt.NewClient(opts)
	logger.Debug("Attempting MQTT connect...")
	if token := client.Connect(); token.Wait() && token.Error() != nil {
		logger.Error(fmt.Sprintf("MQTT connect failed: %v", token.Error()))
	}

	for {
		select {
		case <-ctx.Done():
			logger.Debug("!!!!! Sensor Data Processing shutting down...")
			_ = db.Close()
			client.Disconnect(250)
			return
		default:
			// do work
			time.Sleep(200 * time.Millisecond)
		}
	}
}

func initDB(path string) (*sql.DB, error) {
	// modernc.org/sqlite registers driver name "sqlite"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		return nil, err
	}

	if err := ensureTable(db); err != nil {
		return nil, err
	}
	return db, nil
}

func ensureTable(db *sql.DB) error {
	schema := `
	CREATE TABLE IF NOT EXISTS SENSORS (
		ID INTEGER PRIMARY KEY AUTOINCREMENT,
		TIME TEXT,
		SENSORID INTEGER,
		MODEL TEXT,
		CHANNEL TEXT,
		BATTERY INTEGER,
		TEMPERATURE NUMERIC,
		HUMIDITY NUMERIC,
		WIND_SPEED NUMERIC,
		RAIN_IN NUMERIC,
		RAIN_CHANGE NUMERIC,
		RAIN_HOUR NUMERIC,
		RAIN_DAY NUMERIC,
		RAIN_WEEK NUMERIC,
		RAIN_MONTH NUMERIC,
		RAIN_TIME TEXT,
		SENSORNAME TEXT,
		STATION TEXT,
		LOCATION TEXT,
		DESCRIPTION TEXT,
		ACTIVE INTEGER
	);`
	if _, err := db.Exec(schema); err != nil {
		return err
	}

	columns, err := db.Query(`PRAGMA table_info(SENSORS)`)
	if err != nil {
		return err
	}
	existing := make(map[string]bool)
	for columns.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := columns.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = columns.Close()
			return err
		}
		existing[name] = true
	}
	if err := columns.Err(); err != nil {
		_ = columns.Close()
		return err
	}
	if err := columns.Close(); err != nil {
		return err
	}

	migrations := []struct {
		name string
		ddl  string
	}{
		{"WIND_SPEED", `ALTER TABLE SENSORS ADD COLUMN WIND_SPEED NUMERIC`},
		{"RAIN_IN", `ALTER TABLE SENSORS ADD COLUMN RAIN_IN NUMERIC`},
		{"RAIN_CHANGE", `ALTER TABLE SENSORS ADD COLUMN RAIN_CHANGE NUMERIC`},
		{"RAIN_HOUR", `ALTER TABLE SENSORS ADD COLUMN RAIN_HOUR NUMERIC`},
		{"RAIN_DAY", `ALTER TABLE SENSORS ADD COLUMN RAIN_DAY NUMERIC`},
		{"RAIN_WEEK", `ALTER TABLE SENSORS ADD COLUMN RAIN_WEEK NUMERIC`},
		{"RAIN_MONTH", `ALTER TABLE SENSORS ADD COLUMN RAIN_MONTH NUMERIC`},
		{"RAIN_TIME", `ALTER TABLE SENSORS ADD COLUMN RAIN_TIME TEXT`},
	}
	for _, migration := range migrations {
		if !existing[migration.name] {
			if _, err := db.Exec(migration.ddl); err != nil {
				return fmt.Errorf("add SENSORS.%s column: %w", migration.name, err)
			}
		}
	}
	return nil
}

func onMessage(c mqtt.Client, m mqtt.Message) {
	topic := string(m.Topic())
	parts := strings.Split(topic, "/")
	if len(parts) < 2 {
		return
	}

	// Get hostname from global variable set in main.go
	hostName, err := getHostname()
	if err != nil {
		logger.Debug(fmt.Sprintf("Error getting hostname: %v", err))
		return
	}
	sStation := hostName // hostname = 'sensorhub' + last 12 hex digits of MAC address of wlan0 without colons
	// parts[0] is "sensorhub", parts[1] is "weather", parts[2] is "sensors", parts[3] is sensorID
	sWeather := parts[1]
	sSensors := parts[2]

	if sWeather != "weather" || sSensors != "sensors" {
		logger.Debug(fmt.Sprintf("topic was not weather/sensors: %v", topic))
		return
	}

	var payload SensorPayload
	if err := json.Unmarshal(m.Payload(), &payload); err != nil {
		return
	}

	sensorID := toInt(payload["id"])

	// Query the fields that are updated from weather messages.
	var (
		curID          int
		curBattery     sql.NullInt64
		curTemperature sql.NullFloat64
		curHumidity    sql.NullFloat64
		curWindSpeed   sql.NullFloat64
		curRainIn      sql.NullFloat64
		curRainChange  sql.NullFloat64
		curRainHour    sql.NullFloat64
		curRainDay     sql.NullFloat64
		curRainWeek    sql.NullFloat64
		curRainMonth   sql.NullFloat64
		curRainTime    sql.NullString
	)

	row := db.QueryRow(
		`SELECT ID, BATTERY, TEMPERATURE, HUMIDITY, WIND_SPEED, RAIN_IN,
		        RAIN_CHANGE, RAIN_HOUR, RAIN_DAY, RAIN_WEEK, RAIN_MONTH, RAIN_TIME
		   FROM SENSORS
		  WHERE SENSORID = ? AND STATION = ? AND MODEL = ?`,
		sensorID, sStation, toString(payload["model"]),
	)

	err = row.Scan(
		&curID, &curBattery, &curTemperature, &curHumidity, &curWindSpeed, &curRainIn,
		&curRainChange, &curRainHour, &curRainDay, &curRainWeek, &curRainMonth, &curRainTime,
	)

	if err == sql.ErrNoRows {
		// Sensor not in DB, Insert full record
		sModel := toString(payload["model"])
		sTime := toString(payload["time"])

		sChannel := " "
		if v, ok := payload["channel"]; ok {
			sChannel = toString(v)
		}

		sBattery := -1
		if v, ok := payload["battery_ok"]; ok {
			sBattery = toInt(v)
		}

		sTemperature := -999.9
		if v, ok := payload["temperature_F"]; ok {
			sTemperature = toFloat(v, -999.9)
		}

		sHumidity := -99.0
		if v, ok := payload["humidity"]; ok {
			sHumidity = toFloat(v, -99.0)
		}

		windSpeed, hasWindSpeed := payloadWindSpeed(payload)
		rainIn, hasRain := payloadNumber(payload["rain_in"])
		var rainChange, rainHour, rainDay, rainWeek, rainMonth any
		var rainTime any
		if hasRain {
			rainChange = nil
			rainHour, rainDay, rainWeek, rainMonth = 0.0, 0.0, 0.0, 0.0
			rainTime = sensorRainTime(payload, time.Now())
		}
		var windValue any
		if hasWindSpeed {
			windValue = windSpeed
		}
		var rainValue any
		if hasRain {
			rainValue = rainIn
		}

		sensorName := "UNKNOWN"
		location := " "
		description := " "
		active := 0

		if _, err := db.Exec(
			`INSERT INTO SENSORS (TIME, SENSORID, MODEL, CHANNEL, BATTERY, TEMPERATURE, HUMIDITY,
			                      WIND_SPEED, RAIN_IN, RAIN_CHANGE, RAIN_HOUR, RAIN_DAY, RAIN_WEEK,
			                      RAIN_MONTH, RAIN_TIME, SENSORNAME, STATION, LOCATION, DESCRIPTION, ACTIVE)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			sTime, sensorID, sModel, sChannel, sBattery, sTemperature, sHumidity,
			windValue, rainValue, rainChange, rainHour, rainDay, rainWeek, rainMonth, rainTime,
			sensorName, sStation, location, description, active,
		); err != nil {
			logger.Error(fmt.Sprintf("Unable to insert sensor reading: %v", err))
		}
		return
	}
	if err != nil {
		logger.Error(fmt.Sprintf("Unable to query sensor reading: %v", err))
		return
	}

	// Sensor already exists in DB, update with overwrite rules
	// Update with overwrite rules since sensor already exists in DB
	newTemperature := nullFloatOrDefault(curTemperature, -999.9) // Use actual temp or -999.9 if no temperature data
	newHumidity := nullFloatOrDefault(curHumidity, -99.0)        // Use actual humidity or -99.0 if no humidity data

	// Only overwrite if the new value is not the default "no data" value
	if v, ok := payload["temperature_F"]; ok {
		newTemperature = toFloat(v, -999.9)
	}

	// Only overwrite if the current value is not the default "no data" value
	if v, ok := payload["humidity"]; ok {
		newHumidity = toFloat(v, -999.9)
	}

	newWindSpeed := nullableFloatValue(curWindSpeed)
	if windSpeed, ok := payloadWindSpeed(payload); ok {
		newWindSpeed = windSpeed
	}

	newRainIn := nullableFloatValue(curRainIn)
	newRainChange := nullableFloatValue(curRainChange)
	newRainHour := nullableFloatValue(curRainHour)
	newRainDay := nullableFloatValue(curRainDay)
	newRainWeek := nullableFloatValue(curRainWeek)
	newRainMonth := nullableFloatValue(curRainMonth)
	newRainTime := nullableStringValue(curRainTime)
	if rainIn, ok := payloadNumber(payload["rain_in"]); ok {
		eventTime := sensorRainTimestamp(payload, time.Now())
		nextRain := calculateRainfall(rainfallState{
			amount: curRainIn,
			hour:   curRainHour, day: curRainDay, week: curRainWeek, month: curRainMonth,
			time: curRainTime,
		}, rainIn, eventTime)
		newRainIn = rainIn
		newRainChange = nextRain.changed
		newRainHour, newRainDay = nextRain.hour, nextRain.day
		newRainWeek, newRainMonth = nextRain.week, nextRain.month
		newRainTime = eventTime.UTC().Format(time.RFC3339Nano)
	} else if curRainIn.Valid {
		eventTime := sensorRainTimestamp(payload, time.Now())
		periods := calculateRainfall(rainfallState{
			amount: curRainIn,
			hour:   curRainHour, day: curRainDay, week: curRainWeek, month: curRainMonth,
			time: curRainTime,
		}, curRainIn.Float64, eventTime)
		newRainHour, newRainDay = periods.hour, periods.day
		newRainWeek, newRainMonth = periods.week, periods.month
	}

	newBattery := int(curBattery.Int64)
	if newBattery != -1 {
		if _, ok := payload["battery_ok"]; ok {
			newBattery = toInt(payload["battery_ok"])
		}
	}

	newTime := toString(payload["time"])

	// Update the existing record with data from the payload, using the overwrite rules
	if _, err := db.Exec(
		`UPDATE SENSORS SET TIME = ?, BATTERY = ?, TEMPERATURE = ?, HUMIDITY = ?,
		                     WIND_SPEED = ?, RAIN_IN = ?, RAIN_CHANGE = ?, RAIN_HOUR = ?,
		                     RAIN_DAY = ?, RAIN_WEEK = ?, RAIN_MONTH = ?, RAIN_TIME = ?
		  WHERE ID = ? AND STATION = ? AND MODEL = ?`,
		newTime, newBattery, newTemperature, newHumidity, newWindSpeed,
		newRainIn, newRainChange, newRainHour, newRainDay, newRainWeek, newRainMonth, newRainTime,
		curID, sStation, toString(payload["model"]),
	); err != nil {
		logger.Error(fmt.Sprintf("Unable to update sensor reading: %v", err))
	}
}

type rainfallState struct {
	amount sql.NullFloat64
	hour   sql.NullFloat64
	day    sql.NullFloat64
	week   sql.NullFloat64
	month  sql.NullFloat64
	time   sql.NullString
}

type rainfallUpdate struct {
	changed sql.NullFloat64
	hour    float64
	day     float64
	week    float64
	month   float64
}

func calculateRainfall(previous rainfallState, amount float64, at time.Time) rainfallUpdate {
	var delta sql.NullFloat64
	if previous.amount.Valid {
		difference := amount - previous.amount.Float64
		if difference >= 0 {
			delta = sql.NullFloat64{Float64: difference, Valid: true}
		}
	}

	previousTime, timeValid := parseStoredRainTime(previous.time)
	current := at.In(time.Local)
	sameHour := timeValid && previousTime.In(time.Local).Truncate(time.Hour).Equal(current.Truncate(time.Hour))
	sameDay := timeValid && sameCalendarDay(previousTime.In(time.Local), current)
	sameWeek := timeValid && sameISOWeek(previousTime.In(time.Local), current)
	sameMonth := timeValid && previousTime.In(time.Local).Year() == current.Year() &&
		previousTime.In(time.Local).Month() == current.Month()

	return rainfallUpdate{
		changed: delta,
		hour:    nextRainTotal(previous.hour, sameHour, delta),
		day:     nextRainTotal(previous.day, sameDay, delta),
		week:    nextRainTotal(previous.week, sameWeek, delta),
		month:   nextRainTotal(previous.month, sameMonth, delta),
	}
}

func nextRainTotal(previous sql.NullFloat64, samePeriod bool, delta sql.NullFloat64) float64 {
	total := 0.0
	if samePeriod && previous.Valid {
		total = previous.Float64
	}
	if delta.Valid {
		total += delta.Float64
	}
	return total
}

func sameCalendarDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func sameISOWeek(a, b time.Time) bool {
	ay, aw := a.ISOWeek()
	by, bw := b.ISOWeek()
	return ay == by && aw == bw
}

func parseStoredRainTime(value sql.NullString) (time.Time, bool) {
	if !value.Valid {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String)
	return parsed, err == nil
}

func sensorRainTimestamp(payload SensorPayload, fallback time.Time) time.Time {
	rawTime, ok := payload["time"]
	if !ok {
		return fallback
	}
	value := toString(rawTime)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		var parsed time.Time
		var err error
		if layout == time.RFC3339Nano {
			parsed, err = time.Parse(layout, value)
		} else {
			parsed, err = time.ParseInLocation(layout, value, time.Local)
		}
		if err == nil {
			return parsed
		}
	}
	logger.Warn(fmt.Sprintf("Invalid sensor timestamp %q; using receive time for rainfall totals", value))
	return fallback
}

func sensorRainTime(payload SensorPayload, fallback time.Time) string {
	return sensorRainTimestamp(payload, fallback).UTC().Format(time.RFC3339Nano)
}

func payloadNumber(value any) (float64, bool) {
	number, ok := value.(float64)
	if !ok {
		if integer, isInt := value.(int); isInt {
			number, ok = float64(integer), true
		}
	}
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return number, true
}

func payloadWindSpeed(payload SensorPayload) (float64, bool) {
	for _, key := range []string{"wind_speed_mi_h", "wind_avg_mi_h", "wind_speed_mph", "wind_speed"} {
		if value, ok := payloadNumber(payload[key]); ok {
			return value, true
		}
	}
	for _, key := range []string{"wind_speed_km_h", "wind_avg_km_h"} {
		if value, ok := payloadNumber(payload[key]); ok {
			return value * 0.6213711922, true
		}
	}
	return 0, false
}

func nullableFloatValue(value sql.NullFloat64) any {
	if !value.Valid {
		return nil
	}
	return value.Float64
}

func nullableStringValue(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		if math.Trunc(x) == x {
			return fmt.Sprintf("%.0f", x)
		}
		return fmt.Sprintf("%v", x)
	case float32:
		f := float64(x)
		if math.Trunc(f) == f {
			return fmt.Sprintf("%.0f", f)
		}
		return fmt.Sprintf("%v", f)
	case int:
		return fmt.Sprintf("%d", x)
	case int64:
		return fmt.Sprintf("%d", x)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		i, _ := x.Int64()
		return int(i)
	default:
		var i int
		_, _ = fmt.Sscanf(fmt.Sprintf("%v", v), "%d", &i)
		return i
	}
}

func toFloat(v any, def float64) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return def
		}
		return f
	case int:
		return float64(x)
	case int64:
		return float64(x)
	default:
		return def
	}
}

func nullFloatOrDefault(n sql.NullFloat64, def float64) float64 {
	if !n.Valid {
		return def
	}
	return n.Float64
}

func MACForInterface(name string) (string, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return "", err
	}
	if len(iface.HardwareAddr) == 0 {
		return "", errors.New("interface has no hardware (MAC) address")
	}
	return iface.HardwareAddr.String(), nil
}
