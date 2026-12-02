//go:build !sms

package vless

import (
	"context"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/common/bufio"
	N "github.com/sagernet/sing/common/network"
)

// meter — счётчик трафика через VLESS (для карточки «Нагрузка», 1.13.2).
// Считает байты между клиентами (прокси-клиент Keenetic) и sing-box:
// «вниз» — что отдали клиентам, «вверх» — что приняли от них.
type meter struct {
	up, down atomic.Int64
	conns    atomic.Int32

	// 1.18.9: очередь новых соединений. Каждое новое соединение — это
	// шифрованное рукопожатие с сервером VLESS; на слабом процессоре сотни
	// одновременных рукопожатий (обновление приложений, «шторм» после
	// обрыва) кладут роутер. Одновременно устанавливается не больше
	// limitN соединений, остальные ждут своей очереди (до 10 с).
	slotsOnce sync.Once
	slots     chan struct{}
	waiting   atomic.Int32
	delayed   atomic.Int64 // сколько соединений ждали очереди
	dropped   atomic.Int64 // сколько не дождались (закрыты)
}

// LimitN — сколько соединений устанавливается одновременно.
func LimitN() int {
	switch runtime.GOARCH {
	case "mips", "mipsle", "mips64", "mips64le", "arm":
		return 32
	}
	return 128
}

func (m *meter) acquire(ctx context.Context) (release func(), ok bool) {
	m.slotsOnce.Do(func() { m.slots = make(chan struct{}, LimitN()) })
	var once sync.Once
	rel := func() { once.Do(func() { <-m.slots }) }
	select {
	case m.slots <- struct{}{}:
	default:
		m.delayed.Add(1)
		m.waiting.Add(1)
		t := time.NewTimer(10 * time.Second)
		select {
		case m.slots <- struct{}{}:
			m.waiting.Add(-1)
			t.Stop()
		case <-t.C:
			m.waiting.Add(-1)
			m.dropped.Add(1)
			return func() {}, false
		case <-ctx.Done():
			m.waiting.Add(-1)
			t.Stop()
			return func() {}, false
		}
	}
	// место освобождается, когда соединение закрыто или через 4 с —
	// к этому времени рукопожатие уже прошло (или не пройдёт)
	time.AfterFunc(4*time.Second, rel)
	return rel, true
}

var _ adapter.ConnectionTracker = (*meter)(nil)

type countedConn struct {
	*bufio.CounterConn
	once sync.Once
	m    *meter
	rel  func()
}

func (c *countedConn) Close() error {
	c.once.Do(func() { c.m.conns.Add(-1); c.rel() })
	return c.CounterConn.Close()
}

type countedPacket struct {
	*bufio.CounterPacketConn
	once sync.Once
	m    *meter
}

func (c *countedPacket) Close() error {
	c.once.Do(func() { c.m.conns.Add(-1) })
	return c.CounterPacketConn.Close()
}

func (m *meter) RoutedConnection(ctx context.Context, conn net.Conn, _ adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) net.Conn {
	rel, ok := m.acquire(ctx)
	if !ok {
		conn.Close() // не дождалось очереди: клиент повторит позже
	}
	m.conns.Add(1)
	return &countedConn{CounterConn: bufio.NewInt64CounterConn(conn, []*atomic.Int64{&m.up}, []*atomic.Int64{&m.down}), m: m, rel: rel}
}

func (m *meter) RoutedPacketConnection(_ context.Context, conn N.PacketConn, _ adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) N.PacketConn {
	m.conns.Add(1)
	return &countedPacket{CounterPacketConn: bufio.NewInt64CounterPacketConn(conn, []*atomic.Int64{&m.up}, nil, []*atomic.Int64{&m.down}, nil), m: m}
}

// QueueStats — очередь соединений: ждут сейчас, ждали всего, не дождались, предел.
func (e *Engine) QueueStats() (waiting int, delayed, dropped int64, limit int) {
	return int(e.meter.waiting.Load()), e.meter.delayed.Load(), e.meter.dropped.Load(), LimitN()
}

// Counters — сколько байт прошло через VLESS с запуска программы и сколько
// соединений открыто сейчас.
func (e *Engine) Counters() (up, down int64, conns int) {
	return e.meter.up.Load(), e.meter.down.Load(), int(e.meter.conns.Load())
}
