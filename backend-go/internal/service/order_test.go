package service

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewOrderNoHasEnoughEntropyAndFitsSchema(t *testing.T) {
	seen := make(map[string]struct{}, 1000)
	now := time.Now()
	for i := 0; i < 1000; i++ {
		orderNo, err := newOrderNo(now)
		if err != nil {
			t.Fatalf("newOrderNo: %v", err)
		}
		if len(orderNo) != 32 {
			t.Fatalf("order number length = %d, want 32: %q", len(orderNo), orderNo)
		}
		if !strings.HasPrefix(orderNo, "ORD") {
			t.Fatalf("order number missing ORD prefix: %q", orderNo)
		}
		if _, ok := seen[orderNo]; ok {
			t.Fatalf("duplicate order number generated: %q", orderNo)
		}
		seen[orderNo] = struct{}{}
	}
}

func TestIsDuplicateKeyError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "mysql", err: errors.New("Error 1062: Duplicate entry 'ORD1' for key 'orders.idx_order_no'"), want: true},
		{name: "sqlite", err: errors.New("UNIQUE constraint failed: orders.order_no"), want: true},
		{name: "other", err: errors.New("database is locked"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDuplicateKeyError(tc.err); got != tc.want {
				t.Fatalf("isDuplicateKeyError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
