package main

import (
	"context"
	"time"
)

// At most twelve indexed month summaries per sensor. Retention may have
// already removed all raw observations from an earlier month.
const yearPeakSQL = `(SELECT MAX(m.WIND_MAX) FROM WEATHER_STATISTICS m
 WHERE m.SENSOR_KEY=SENSORS.ID AND m.PERIOD_TYPE='MONTH'
 AND m.PERIOD_START>=? AND m.PERIOD_START<?) AS WIND_MAX_YEAR`

func yearStart(t time.Time) time.Time {
	return time.Date(t.Local().Year(), 1, 1, 0, 0, 0, 0, time.Local)
}

func sensorMaps(ctx context.Context, columns, suffix string, args ...any) ([]map[string]any, error) {
	start := yearStart(weatherNow())
	return queryMaps(ctx, "SELECT "+columns+","+yearPeakSQL+" FROM SENSORS"+suffix, append([]any{stamp(start), stamp(start.AddDate(1, 0, 0))}, args...)...)
}

type windYear struct {
	Sensor int      `json:"SENSOR_KEY"`
	Period string   `json:"PERIOD_TYPE"`
	Start  string   `json:"PERIOD_START"`
	Label  string   `json:"PERIOD_LABEL"`
	Max    float64  `json:"WIND_MAX"`
	At     string   `json:"WIND_MAX_TIME"`
	Sum    float64  `json:"WIND_SUM"`
	Count  int64    `json:"WIND_SAMPLE_COUNT"`
	Rain   *float64 `json:"RAIN_TOTAL"`
}

// Group before paging, and filter on the local year start, not month start.
func windYears(ctx context.Context, id int, start, end time.Time, offset int) ([]windYear, error) {
	rows, err := db.QueryContext(ctx, `SELECT PERIOD_START,WIND_MAX,WIND_MAX_TIME,WIND_SUM,WIND_SAMPLE_COUNT
 FROM WEATHER_STATISTICS WHERE SENSOR_KEY=? AND PERIOD_TYPE='MONTH' AND WIND_MAX IS NOT NULL
 ORDER BY PERIOD_START DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []windYear{}
	var previous string
	for rows.Next() {
		var month, at string
		var peak, sum float64
		var count int64
		if err := rows.Scan(&month, &peak, &at, &sum, &count); err != nil {
			return nil, err
		}
		t, err := time.Parse(time.RFC3339Nano, month)
		if err != nil {
			return nil, err
		}
		y := yearStart(t)
		if y.Before(start) || (!end.IsZero() && !y.Before(end)) {
			continue
		}
		key := stamp(y)
		if key != previous {
			previous = key
			if offset > 0 {
				offset--
				continue
			}
			if len(out) == 500 {
				break
			}
			out = append(out, windYear{Sensor: id, Period: "YEAR", Start: key, Label: y.Format("2006")})
		}
		if len(out) == 0 {
			continue
		}
		item := &out[len(out)-1]
		// Equal peaks in earlier months win ties.
		if peak >= item.Max {
			item.Max = peak
			item.At = at
		}
		item.Sum += sum
		item.Count += count
	}
	return out, rows.Err()
}
