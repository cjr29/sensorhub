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
	result, err := db.ExecContext(ctx, `DELETE FROM SENSORS WHERE SENSORNAME='UNKNOWN' AND ACTIVE=0
 AND trim(COALESCE(LOCATION,''))='' AND trim(COALESCE(DESCRIPTION,''))=''
 AND RAIN_IN IS NULL AND WIND_SPEED IS NULL AND WIND_DIRECTION IS NULL
 AND datetime(TIME)<datetime('now','-1 hour')`)
	if err != nil {
		return 0, err
	}
	days, e := strconv.Atoi(os.Getenv("WEATHER_RETENTION_DAYS"))
	if e == nil && days > 0 && days <= 36500 {
		_, err = db.ExecContext(ctx, "DELETE FROM WEATHER_READINGS WHERE TIMESTAMP_UTC<?", stamp(time.Now().UTC().AddDate(0, 0, -days)))
		if err != nil {
			return 0, err
		}
	}
	return result.RowsAffected()
}
