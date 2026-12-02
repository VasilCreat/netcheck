//go:build sms

// Package vless — в «Трафик SMS» VLESS нет: sing-box в программу не попадает.
// Здесь — пустой двигатель с тем же видом, чтобы остальная программа
// собиралась без изменений; все вызовы ничего не делают.
package vless

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

var errNoVless = errors.New("в «Трафик SMS» VLESS нет")

type Engine struct {
	dir  string
	cfg  func() Conf
	Send func(down bool, text string)

	mu      sync.Mutex
	st      Status
	servers []Server
	demo    bool
	demoSel string
	subInfo *SubInfo
}

func New(dataDir string, cfg func() Conf) *Engine {
	d := filepath.Join(dataDir, "vless")
	e := &Engine{dir: d, cfg: cfg}
	if _, err := os.Stat(d); err == nil {
		e.loadSubInfo()
	}
	return e
}

func (e *Engine) LogPath() string         { return filepath.Join(e.dir, "sing-box.log") }
func (e *Engine) ServerHosts() []string   { return nil }
func (e *Engine) Run(ctx context.Context) { <-ctx.Done() }
func (e *Engine) Reload(force bool)       {}
func (e *Engine) Status() Status {
	return Status{Mode: "auto", Servers: []Server{}, Excluded: []string{}, Skipped: []string{}}
}
func (e *Engine) TestNow(ctx context.Context) error     { return errNoVless }
func (e *Engine) Select(tag string) error               { return errNoVless }
func (e *Engine) Tags() []string                        { return nil }
func (e *Engine) Stop()                                 {}
func (e *Engine) Counters() (up, down int64, conns int) { return 0, 0, 0 }
func (e *Engine) QueueStats() (waiting int, delayed, dropped int64, limit int) {
	return 0, 0, 0, 0
}
