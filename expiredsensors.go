package main

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"
)

func removeExpiredSensors(ctx context.Context, wg *sync.WaitGroup, logger *slog.Logger) {
	defer wg.Done()
	tick := time.NewTicker(2 * time.Hour)
	defer tick.Stop()
	for {
		if _, err := deleteExpiredSensors(ctx, db); err != nil {
			logger.Error("Sensor cleanup failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Keep configured sensors and weather baselines through outages. Only
// unconfigured, inactive discoveries without weather data can expire.
func deleteExpiredSensors(ctx context.Context, db *sql.DB) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT ID,TIME FROM SENSORS WHERE SENSORNAME='UNKNOWN' AND ACTIVE=0
 AND trim(COALESCE(LOCATION,''))='' AND trim(COALESCE(DESCRIPTION,''))=''
 AND RAIN_IN IS NULL AND WIND_SPEED IS NULL AND WIND_DIRECTION IS NULL
`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cutoff := time.Now().Add(-time.Hour)
	var expired []int64
	for rows.Next() {
		var id int64
		var raw sql.NullString
		if err = rows.Scan(&id, &raw); err != nil {
			return 0, err
		}
		if at, ok := latestPossibleTime(raw.String); ok && at.Before(cutoff) {
			expired = append(expired, id)
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range expired {
		if _, err = tx.ExecContext(ctx, "DELETE FROM SENSORS WHERE ID=?", id); err != nil {
			return 0, err
		}
	}
	days, e := strconv.Atoi(os.Getenv("WEATHER_RETENTION_DAYS"))
	if e == nil && days > 0 && days <= 36500 {
		_, err = tx.ExecContext(ctx, "DELETE FROM WEATHER_READINGS WHERE TIMESTAMP_UTC<?", stamp(time.Now().UTC().AddDate(0, 0, -days)))
		if err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(expired)), nil
}
