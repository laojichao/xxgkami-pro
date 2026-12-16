package model

import (
	"database/sql/driver"
	"fmt"
)

// NullableString maps an empty Go string to SQL NULL and scans SQL NULL back
// to an empty string. It exists for columns that are nullable but whose
// callers expect a plain string (notably users.email, which is unique and may
// be omitted by social-registration flows).
type NullableString string

// Value implements driver.Valuer.
func (s NullableString) Value() (driver.Value, error) {
	if s == "" {
		return nil, nil
	}
	return string(s), nil
}

// Scan implements sql.Scanner.
func (s *NullableString) Scan(value any) error {
	if value == nil {
		*s = ""
		return nil
	}
	switch v := value.(type) {
	case string:
		*s = NullableString(v)
	case []byte:
		*s = NullableString(string(v))
	default:
		return fmt.Errorf("unsupported NullableString type %T", value)
	}
	return nil
}
