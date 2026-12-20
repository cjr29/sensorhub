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
)

var (
	dbPath     = "/var/sensorhub/weather.db"
	macAddress string

	client mqtt.Client
)

type SensorPayload map[string]any

func processSensorData(ctx context.Context, wg *sync.WaitGroup, logger *slog.Logger) {
	defer wg.Done()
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

			client.Disconnect(250)
			return
		default:
			// do work
			time.Sleep(200 * time.Millisecond)
		}
	}
}

func onMessage(c mqtt.Client, m mqtt.Message) {
	topic := string(m.Topic())
	parts := strings.Split(topic, "/")
	if len(parts) < 3 || parts[0] != "sensorhub" {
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

	if err := storeReport(sStation, sensorID, payload); err != nil {
		logger.Error("Store sensor report", "err", err)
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
	sameHour := timeValid && periodStarts(previousTime)[0].Equal(periodStarts(current)[0])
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
	if parsed, ok := parseReportTime(value); ok {
		return parsed
	}
	logger.Warn("Invalid sensor timestamp, using receive time", "time", value)
	return fallback
}

func parseReportTime(value string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		var parsed time.Time
		var err error
		if layout == time.RFC3339Nano {
			parsed, err = time.Parse(layout, value)
		} else {
			parsed, err = time.ParseInLocation(layout, value, time.Local)
		}
		if err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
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
		if value, ok := payloadNumber(payload[key]); ok && value >= 0 {
			return value, true
		}
	}
	for _, key := range []string{"wind_speed_km_h", "wind_avg_km_h"} {
		if value, ok := payloadNumber(payload[key]); ok && value >= 0 {
			return value * 0.6213711922, true
		}
	}
	return 0, false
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

// For cleanup and migration only, use the later possible instant in a
// repeated local hour. An explicit RFC3339 offset always takes precedence.
func latestPossibleTime(raw string) (time.Time, bool) {
	if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return at, true
	}
	at, ok := parseReportTime(raw)
	if !ok {
		return time.Time{}, false
	}
	_, end := at.ZoneBounds()
	if !end.IsZero() {
		_, before := at.Zone()
		_, after := end.Zone()
		if before > after {
			later := at.Add(time.Duration(before-after) * time.Second)
			if later.Format(time.DateTime) == at.Format(time.DateTime) {
				return later, true
			}
		}
	}
	return at, true
}
