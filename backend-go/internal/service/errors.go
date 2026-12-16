package service

import (
	"errors"
	"fmt"
)

// ErrorKind is a stable machine-readable business error category. Callers
// must branch on this value instead of matching localized message text.
type ErrorKind string

const (
	ErrKindInvalidAPIKey      ErrorKind = "invalid_api_key"
	ErrKindAPIKeyDisabled     ErrorKind = "api_key_disabled"
	ErrKindNotFound           ErrorKind = "not_found"
	ErrKindExpired            ErrorKind = "expired"
	ErrKindMerged             ErrorKind = "merged"
	ErrKindUsed               ErrorKind = "used"
	ErrKindNoCount            ErrorKind = "no_count"
	ErrKindReverifyDenied     ErrorKind = "reverify_denied"
	ErrKindMachineCodeNeeded  ErrorKind = "machine_code_required"
	ErrKindMachineCodeInvalid ErrorKind = "machine_code_mismatch"
	ErrKindSpecOnceUsed       ErrorKind = "spec_once_used"
	ErrKindExclusive          ErrorKind = "exclusive_card"
	ErrKindDeviceInUse        ErrorKind = "device_in_use"
	ErrKindConflict           ErrorKind = "conflict"
)

// AppError is a business error with an explicit HTTP status code.
type AppError struct {
	Code    int
	Kind    ErrorKind
	Message string
}

func (e *AppError) Error() string { return e.Message }

func NewAppError(code int, message string) *AppError {
	return &AppError{Code: code, Message: message}
}

// NewAppErrorKind builds an AppError with a stable machine-readable kind.
func NewAppErrorKind(code int, kind ErrorKind, message string) *AppError {
	return &AppError{Code: code, Kind: kind, Message: message}
}

// ErrorKindOf returns the stable kind carried by err, if any.
func ErrorKindOf(err error) ErrorKind {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr.Kind
	}
	return ""
}

func Errf(code int, format string, args ...any) *AppError {
	return &AppError{Code: code, Message: fmt.Sprintf(format, args...)}
}
