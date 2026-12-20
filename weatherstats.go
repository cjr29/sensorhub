package main

import (
	"database/sql"
	"strings"
	"time"
)

// Fixed precision keeps indexed text ranges in chronological order.
const utcLayout = "2006-01-02T15:04:05.000000000Z"

func stamp(t time.Time) string { return t.UTC().Format(utcLayout) }

var periods = [4]string{"HOUR", "DAY", "WEEK", "MONTH"}

func periodStarts(at time.Time) [4]time.Time {
	t := at.Local()
	y, m, d := t.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	// Subtract minutes instead of truncating UTC in fractional-offset zones.
	hour := t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
	return [4]time.Time{hour, day, day.AddDate(0, 0, -(int(day.Weekday())+6)%7), time.Date(y, m, 1, 0, 0, 0, 0, time.Local)}
}

func storeReport(station string, id int, p SensorPayload) error {
	at := sensorRainTimestamp(p, time.Now())
	raw := toString(p["time"])
	if p["time"] == nil {
		raw = stamp(at)
	}
	channel := " "
	if p["channel"] != nil && strings.TrimSpace(toString(p["channel"])) != "" {
		channel = strings.TrimSpace(toString(p["channel"]))
	}
	model := toString(p["model"])
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var key int64
	var last, directionTime, windTime, tempAfter, humidityAfter, windAfter sql.NullString
	var rain rainfallState
	err = tx.QueryRow(`SELECT ID,TIME,WIND_DIRECTION_TIME,WIND_TIME,RAIN_IN,RAIN_TIME,RAIN_HOUR,RAIN_DAY,RAIN_WEEK,RAIN_MONTH,TEMPERATURE_AFTER,HUMIDITY_AFTER,WIND_AFTER
 FROM SENSORS LEFT JOIN SENSOR_FRESHNESS ON SENSOR_KEY=ID WHERE STATION=? AND MODEL=? AND SENSORID=? AND COALESCE(NULLIF(TRIM(CHANNEL),''),' ')=?
 ORDER BY ID LIMIT 1`, station, model, id, channel).Scan(&key, &last, &directionTime, &windTime, &rain.amount, &rain.time, &rain.hour, &rain.day, &rain.week, &rain.month, &tempAfter, &humidityAfter, &windAfter)
	if err == sql.ErrNoRows {
		result, e := tx.Exec(`INSERT INTO SENSORS(STATION,MODEL,SENSORID,CHANNEL,SENSORNAME,LOCATION,DESCRIPTION,ACTIVE,BATTERY,TEMPERATURE,HUMIDITY)
 VALUES(?,?,?,?,'UNKNOWN',' ',' ',0,-1,-999.9,-99)`, station, model, id, channel)
		if e != nil {
			return e
		}
		key, err = result.LastInsertId()
	}
	if err != nil {
		return err
	}
	latest, _ := parseReportTime(last.String)
	if !at.Before(latest) {
		var battery any
		if p["battery_ok"] != nil {
			battery = toInt(p["battery_ok"])
		}
		if _, err = tx.Exec("UPDATE SENSORS SET TIME=?,BATTERY=COALESCE(?,BATTERY) WHERE ID=?", raw, battery, key); err != nil {
			return err
		}
	}
	var temp, humidity, tempStamp, humidityStamp any
	if v, ok := payloadNumber(p["temperature_F"]); ok && (!tempAfter.Valid || stamp(at) > tempAfter.String) {
		temp, tempStamp = v, stamp(at)
	}
	if v, ok := payloadNumber(p["humidity"]); ok && (!humidityAfter.Valid || stamp(at) > humidityAfter.String) {
		humidity, humidityStamp = v, stamp(at)
	}
	if temp != nil || humidity != nil {
		if _, err = tx.Exec("UPDATE SENSORS SET TEMPERATURE=COALESCE(?,TEMPERATURE),HUMIDITY=COALESCE(?,HUMIDITY) WHERE ID=?", temp, humidity, key); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO SENSOR_FRESHNESS(SENSOR_KEY,TEMPERATURE_AFTER,HUMIDITY_AFTER) VALUES(?,?,?)
 ON CONFLICT(SENSOR_KEY) DO UPDATE SET TEMPERATURE_AFTER=COALESCE(excluded.TEMPERATURE_AFTER,TEMPERATURE_AFTER),
 HUMIDITY_AFTER=COALESCE(excluded.HUMIDITY_AFTER,HUMIDITY_AFTER)`, key, tempStamp, humidityStamp); err != nil {
			return err
		}
	}
	// Independent timestamps allow split reports and delayed measurements.
	previousRain, _ := parseStoredRainTime(rain.time)
	if !windTime.Valid {
		windTime = windAfter
	}
	previousWind, _ := parseStoredRainTime(windTime)
	amount, hasRain := payloadNumber(p["rain_in"])
	speed, hasWind := payloadWindSpeed(p)
	hasRain = hasRain && amount >= 0 && at.After(previousRain)
	hasWind = hasWind && at.After(previousWind)
	var counter, change, wind, direction any
	previousDirection, _ := parseStoredRainTime(directionTime)
	if degrees, ok := payloadNumber(p["wind_dir_deg"]); ok && degrees >= 0 && degrees < 360 && at.After(previousDirection) {
		direction = degrees
		if _, err = tx.Exec("UPDATE SENSORS SET WIND_DIRECTION=?,WIND_DIRECTION_TIME=? WHERE ID=?", degrees, stamp(at), key); err != nil {
			return err
		}
	}
	var totals [4]any
	if hasRain {
		// A newer non-rain packet may already have reset the display columns.
		if rain.amount.Valid && periodStarts(previousRain)[0].Before(periodStarts(latest)[0]) && !at.After(latest) {
			for i, start := range periodStarts(previousRain) {
				dest := []*sql.NullFloat64{&rain.hour, &rain.day, &rain.week, &rain.month}[i]
				err = tx.QueryRow("SELECT RAIN_TOTAL FROM WEATHER_STATISTICS WHERE SENSOR_KEY=? AND PERIOD_TYPE=? AND PERIOD_START=? AND RAIN_TOTAL IS NOT NULL", key, periods[i], stamp(start)).Scan(dest)
				if err != nil && err != sql.ErrNoRows {
					return err
				}
			}
		}
		next := calculateRainfall(rain, amount, at)
		counter, change = amount, next.changed
		totals = [4]any{next.hour, next.day, next.week, next.month}
		_, err = tx.Exec(`UPDATE SENSORS SET RAIN_IN=?,RAIN_TIME=?,RAIN_CHANGE=?,RAIN_HOUR=?,RAIN_DAY=?,RAIN_WEEK=?,RAIN_MONTH=? WHERE ID=?`, amount, stamp(at), change, next.hour, next.day, next.week, next.month, key)
		if err != nil {
			return err
		}
	} else if rain.amount.Valid && at.After(previousRain) && !at.Before(latest) {
		next := calculateRainfall(rain, rain.amount.Float64, at)
		_, err = tx.Exec(`UPDATE SENSORS SET RAIN_HOUR=?,RAIN_DAY=?,RAIN_WEEK=?,RAIN_MONTH=? WHERE ID=?`, next.hour, next.day, next.week, next.month, key)
		if err != nil {
			return err
		}
	}
	if hasWind {
		wind = speed
		_, err = tx.Exec(`UPDATE SENSORS SET WIND_SPEED=?,WIND_TIME=?,
 WIND_MAX_TIME=CASE WHEN WIND_MAX IS NULL OR WIND_MAX<? THEN ? ELSE WIND_MAX_TIME END,
 WIND_MAX=max(COALESCE(WIND_MAX,0),?) WHERE ID=?`, speed, stamp(at), speed, stamp(at), speed, key)
		if err != nil {
			return err
		}
	}
	if hasRain || hasWind || direction != nil {
		if err = archiveReport(tx, key, at, counter, change, wind, direction, totals); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func archiveReport(tx *sql.Tx, key int64, at time.Time, counter, change, wind, direction any, totals [4]any) error {
	hasWind := wind != nil
	var err error
	_, err = tx.Exec(`INSERT INTO WEATHER_READINGS(SENSOR_KEY,TIMESTAMP_UTC,RAIN_COUNTER,RAIN_CHANGE,WIND_SPEED,WIND_DIRECTION) VALUES(?,?,?,?,?,?)`, key, stamp(at), counter, change, wind, direction)
	if err != nil {
		return err
	}
	for i, start := range periodStarts(at) {
		var maxAt any
		if hasWind {
			maxAt = stamp(at)
		}
		var peak sql.NullFloat64
		err = tx.QueryRow(`INSERT INTO WEATHER_STATISTICS(SENSOR_KEY,PERIOD_TYPE,PERIOD_START,RAIN_TOTAL,WIND_MAX,WIND_MAX_TIME,WIND_SUM,WIND_SAMPLE_COUNT)
 VALUES(?,?,?,?,?,?,COALESCE(?,0),? IS NOT NULL)
 ON CONFLICT(SENSOR_KEY,PERIOD_TYPE,PERIOD_START) DO UPDATE SET
 RAIN_TOTAL=COALESCE(excluded.RAIN_TOTAL,RAIN_TOTAL),
 WIND_MAX_TIME=CASE WHEN WIND_MAX IS NULL OR WIND_MAX<excluded.WIND_MAX THEN excluded.WIND_MAX_TIME ELSE WIND_MAX_TIME END,
 WIND_MAX=CASE WHEN WIND_MAX IS NULL OR WIND_MAX<excluded.WIND_MAX THEN excluded.WIND_MAX ELSE WIND_MAX END,
 WIND_SUM=WIND_SUM+excluded.WIND_SUM,WIND_SAMPLE_COUNT=WIND_SAMPLE_COUNT+excluded.WIND_SAMPLE_COUNT
 RETURNING WIND_MAX`, key, periods[i], stamp(start), totals[i], wind, maxAt, wind, wind).Scan(&peak)
		if err != nil {
			return err
		}
		if hasWind {
			if _, err = tx.Exec("UPDATE SENSORS SET WIND_MAX_"+periods[i]+"=? WHERE ID=?", peak, key); err != nil {
				return err
			}
		}
	}
	return nil
}
