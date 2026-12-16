package service

import (
	"strings"
	"time"
)

// withSQLiteRetry retries a transaction when SQLite reports SQLITE_BUSY.
// MySQL and other drivers return errors unchanged. The backoff is 50ms,
// 100ms and 200ms (three attempts total), which in practice is enough for
// short-lived write contention in development and single-node SQLite setups.
func withSQLiteRetry(fn func() error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = fn()
		if err == nil || !isSQLiteBusyError(err) {
			return err
		}
		if attempt < 2 {
			time.Sleep(time.Duration(50<<attempt) * time.Millisecond)
		}
	}
	return err
}

func isSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "database table is locked")
}
