package main

import (
	"database/sql"
	"testing"
)

func TestUpgradeWithRain(t *testing.T) {
	path := t.TempDir() + "/legacy.db"
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	_, err = legacy.Exec(`CREATE TABLE SENSORS(ID INTEGER PRIMARY KEY AUTOINCREMENT,STATION TEXT,MODEL TEXT,SENSORID INTEGER,CHANNEL TEXT,
 SENSORNAME TEXT,ACTIVE INTEGER,LOCATION TEXT,DESCRIPTION TEXT,TIME TEXT,BATTERY INTEGER,TEMPERATURE NUMERIC,HUMIDITY NUMERIC,
 RAIN_IN NUMERIC,RAIN_TIME TEXT,RAIN_HOUR NUMERIC,RAIN_DAY NUMERIC,RAIN_WEEK NUMERIC,RAIN_MONTH NUMERIC,WIND_SPEED NUMERIC);
 INSERT INTO SENSORS VALUES(13,'Example','m',1,'A','Deck',1,'Yard','Test','2025-06-11T14:00:00Z',1,51,42,3,'2025-06-11T14:00:00Z',0.25,1,2,3,9)`)
	if err != nil {
		t.Fatal(err)
	}
	legacy.Close()
	old := db
	db, err = initDB(path)
	defer func() { db = old }()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = ensureTable(db); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, "PRAGMA user_version", int64(1))
	checkSQL(t, "PRAGMA journal_mode", "wal")
	checkSQL(t, "PRAGMA busy_timeout", int64(5000))
	checkSQL(t, "SELECT COUNT(*) FROM WEATHER_STATISTICS", int64(4))
	checkSQL(t, "SELECT COUNT(*) FROM WEATHER_READINGS", int64(0))
	if err = storeReport("Example", 1, SensorPayload{"model": "m", "channel": "A", "time": "2025-06-11T14:02:00Z", "rain_in": 3.25}); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, "SELECT ID,SENSORNAME,ACTIVE,LOCATION,DESCRIPTION,WIND_SPEED,RAIN_DAY,RAIN_WEEK,RAIN_MONTH FROM SENSORS", int64(13), "Deck", int64(1), "Yard", "Test", int64(9), 1.25, 2.25, 3.25)
}
