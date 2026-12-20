package main

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func initDB(path string) (*sql.DB, error) {
	// modernc.org/sqlite registers driver name "sqlite"
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	if err := ensureTable(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func ensureTable(pool *sql.DB) error {
	db, err := pool.Begin()
	if err != nil {
		return err
	}
	defer db.Rollback()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 2 {
		return fmt.Errorf("unsupported database version %d", version)
	}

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
	for _, name := range []string{"WIND_TIME", "WIND_MAX", "WIND_MAX_TIME", "WIND_MAX_HOUR", "WIND_MAX_DAY", "WIND_MAX_WEEK", "WIND_MAX_MONTH", "WIND_GUST", "WIND_DIRECTION", "WIND_DIRECTION_TIME"} {
		if existing[name] {
			continue
		}
		kind := "NUMERIC"
		if strings.HasSuffix(name, "_TIME") {
			kind = "TEXT"
		}
		if _, err = db.Exec("ALTER TABLE SENSORS ADD COLUMN " + name + " " + kind); err != nil {
			return err
		}
	}
	if _, err = db.Exec(`
 CREATE INDEX IF NOT EXISTS sensor_identity ON SENSORS(STATION, MODEL, SENSORID, CHANNEL);
 CREATE TABLE IF NOT EXISTS WEATHER_READINGS(
 READING_ID INTEGER PRIMARY KEY, SENSOR_KEY INTEGER NOT NULL, TIMESTAMP_UTC TEXT NOT NULL,
 RAIN_COUNTER REAL, RAIN_CHANGE REAL, WIND_SPEED REAL, WIND_GUST REAL, WIND_DIRECTION REAL);
 CREATE INDEX IF NOT EXISTS weather_time ON WEATHER_READINGS(SENSOR_KEY,TIMESTAMP_UTC);
 CREATE INDEX IF NOT EXISTS weather_purge ON WEATHER_READINGS(TIMESTAMP_UTC);
 CREATE TABLE IF NOT EXISTS WEATHER_STATISTICS(
 SENSOR_KEY INTEGER NOT NULL, PERIOD_TYPE TEXT NOT NULL, PERIOD_START TEXT NOT NULL,
 RAIN_TOTAL REAL, WIND_MAX REAL, WIND_MAX_TIME TEXT, WIND_SUM REAL NOT NULL DEFAULT 0,
 WIND_SAMPLE_COUNT INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(SENSOR_KEY, PERIOD_TYPE, PERIOD_START));
 CREATE TABLE IF NOT EXISTS SENSOR_FRESHNESS(
 SENSOR_KEY INTEGER PRIMARY KEY, TEMPERATURE_AFTER TEXT, HUMIDITY_AFTER TEXT, WIND_AFTER TEXT);
 CREATE TRIGGER IF NOT EXISTS clear_sensor_freshness AFTER DELETE ON SENSORS
 BEGIN DELETE FROM SENSOR_FRESHNESS WHERE SENSOR_KEY=OLD.ID; END;
 PRAGMA user_version=2;`); err != nil {
		return err
	}
	if version == 0 {
		if err = seedRain(db); err != nil {
			return err
		}
	}
	if version < 2 {
		if err = seedFreshness(db); err != nil {
			return err
		}
	}
	return db.Commit()
}

// Copy only totals we can date. Never fabricate individual readings.
func seedRain(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT ID,RAIN_TIME,RAIN_HOUR,RAIN_DAY,RAIN_WEEK,RAIN_MONTH FROM SENSORS WHERE RAIN_IN IS NOT NULL")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw sql.NullString
		var totals [4]sql.NullFloat64
		if err = rows.Scan(&id, &raw, &totals[0], &totals[1], &totals[2], &totals[3]); err != nil {
			return err
		}
		at, ok := parseStoredRainTime(raw)
		if !ok {
			continue
		}
		for i, start := range periodStarts(at) {
			if !totals[i].Valid {
				continue
			}
			if _, err = tx.Exec("INSERT OR IGNORE INTO WEATHER_STATISTICS(SENSOR_KEY,PERIOD_TYPE,PERIOD_START,RAIN_TOTAL) VALUES(?,?,?,?)", id, periods[i], stamp(start), totals[i]); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// Use aggregate TIME as a conservative cutoff for legacy measurements
// with no timestamps of their own. Keep these cutoffs private.
func seedFreshness(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT ID,TIME,TEMPERATURE IS NOT NULL AND TEMPERATURE!=-999.9,
 HUMIDITY IS NOT NULL AND HUMIDITY!=-99,WIND_SPEED IS NOT NULL AND WIND_TIME IS NULL FROM SENSORS`)
	if err != nil {
		return err
	}
	defer rows.Close()
	migrated := time.Now()
	for rows.Next() {
		var key int64
		var raw sql.NullString
		var temp, humidity, wind bool
		if err = rows.Scan(&key, &raw, &temp, &humidity, &wind); err != nil {
			return err
		}
		if !temp && !humidity && !wind {
			continue
		}
		at, ok := latestPossibleTime(raw.String)
		if !ok {
			at = migrated
		}
		cutoff := stamp(at)
		_, err = tx.Exec(`INSERT OR IGNORE INTO SENSOR_FRESHNESS(SENSOR_KEY,TEMPERATURE_AFTER,HUMIDITY_AFTER,WIND_AFTER) VALUES(?,CASE WHEN ? THEN ? END,CASE WHEN ? THEN ? END,CASE WHEN ? THEN ? END)`, key, temp, cutoff, humidity, cutoff, wind, cutoff)
		if err != nil {
			return err
		}
	}
	return rows.Err()
}
