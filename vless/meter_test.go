//go:build !sms

package vless

import (
	"context"
	"testing"
	"time"
)

func TestQueue(t *testing.T) {
	var m meter
	n := LimitN()
	var rels []func()
	for i := 0; i < n; i++ {
		r, ok := m.acquire(context.Background())
		if !ok {
			t.Fatal("место должно быть")
		}
		rels = append(rels, r)
	}
	done := make(chan bool)
	go func() { _, ok := m.acquire(context.Background()); done <- ok }()
	time.Sleep(50 * time.Millisecond)
	if m.waiting.Load() != 1 {
		t.Fatal("лишнее соединение должно ждать")
	}
	rels[0]()
	rels[0]() // повторное освобождение безвредно
	if !<-done {
		t.Fatal("после освобождения место должно найтись")
	}
	if m.delayed.Load() != 1 || len(m.slots) != n {
		t.Fatalf("delayed=%d slots=%d", m.delayed.Load(), len(m.slots))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := m.acquire(ctx); ok {
		t.Fatal("отменённое не должно получить место")
	}
}
