package main

import (
	"context"
	"github.com/go-chi/chi/v5"
	"net/http"
	"strconv"
	"time"
)

func registerWeather(r chi.Router) {
	r.Get("/station/{station}/weather", handleGetStationWeather)
	r.Get("/sensor/{id}/weather", handleGetSensorID)
	r.Get("/sensor/{id}/history", weatherArchive(false))
	r.Get("/sensor/{id}/statistics", weatherArchive(true))
}

var weatherNow = time.Now

// Roll over on read even while MQTT is silent. Never overwrite the original
// baseline or historical period state when serving a request.
func currentPeriods(row map[string]any, now time.Time) {
	for _, field := range []string{"RAIN", "WIND"} {
		raw, ok := row[field+"_TIME"].(string)
		if !ok {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			continue
		}
		for i, start := range periodStarts(now) {
			if t.Before(start) {
				if field == "RAIN" {
					row["RAIN_"+periods[i]] = 0
				} else {
					row["WIND_MAX_"+periods[i]] = nil
				}
			}
		}
	}
}
func queryMaps(ctx context.Context, q string, args ...any) ([]map[string]any, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0)
	now := weatherNow()
	for rows.Next() {
		row := make(map[string]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cols {
			ptrs[i] = new(any)
		}
		if err = rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, k := range cols {
			v := *ptrs[i].(*any)
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			row[k] = v
		}
		currentPeriods(row, now)
		result = append(result, row)
	}
	return result, rows.Err()
}

func weatherArchive(summary bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(chi.URLParam(r, "id"))
		if err != nil || id <= 0 {
			http.Error(w, "invalid id", 400)
			return
		}
		q := "SELECT * FROM WEATHER_READINGS WHERE SENSOR_KEY=?"
		column, order := "TIMESTAMP_UTC", "TIMESTAMP_UTC DESC, READING_ID DESC"
		args := []any{id}
		v := r.URL.Query()
		if summary {
			period := v.Get("period")
			switch period {
			case "hour", "day", "week", "month", "year":
			case "":
				period = "day"
			default:
				http.Error(w, "invalid period", 400)
				return
			}
			q = "SELECT * FROM WEATHER_STATISTICS WHERE SENSOR_KEY=? AND PERIOD_TYPE=upper(?)"
			args = append(args, period)
			column, order = "PERIOD_START", "PERIOD_START DESC"
		}
		var start, end time.Time
		for _, name := range []string{"start", "end"} {
			if raw := v.Get(name); raw != "" {
				at, e := time.Parse(time.RFC3339Nano, raw)
				if e != nil || name == "end" && !start.IsZero() && !at.After(start) {
					http.Error(w, "invalid time range", 400)
					return
				}
				if name == "start" {
					start = at
					q += " AND " + column + ">=?"
				} else {
					end = at
					q += " AND " + column + "<?"
				}
				args = append(args, stamp(at))
			}
		}
		offset := 0
		if v.Has("offset") {
			offset, err = strconv.Atoi(v.Get("offset"))
			if err != nil || offset < 0 {
				http.Error(w, "invalid offset", 400)
				return
			}
		}
		if summary && v.Get("period") == "year" {
			years, err := windYears(r.Context(), id, start, end, offset)
			if err != nil {
				http.Error(w, "database error", 500)
				return
			}
			writeJSON(w, 200, years)
			return
		}
		items, err := queryMaps(r.Context(), q+" ORDER BY "+order+" LIMIT 500 OFFSET ?", append(args, offset)...)
		if err != nil {
			http.Error(w, "database error", 500)
			return
		}
		for _, item := range items {
			if item["PERIOD_TYPE"] == "DAY" {
				if raw, ok := item["PERIOD_START"].(string); ok {
					if at, e := time.Parse(time.RFC3339Nano, raw); e == nil {
						item["PERIOD_LABEL"] = at.Local().Format("2006-01-02")
					}
				}
			}
		}
		writeJSON(w, 200, items)
	}
}
