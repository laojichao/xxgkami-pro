package service

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorKindOfWrappedAppError(t *testing.T) {
	base := NewAppErrorKind(400, ErrKindNoCount, "次数不足")
	wrapped := fmt.Errorf("use card: %w", base)
	if got := ErrorKindOf(wrapped); got != ErrKindNoCount {
		t.Fatalf("ErrorKindOf = %q, want %q", got, ErrKindNoCount)
	}
	if got := ErrorKindOf(errors.New("plain")); got != "" {
		t.Fatalf("plain error kind = %q, want empty", got)
	}
}
