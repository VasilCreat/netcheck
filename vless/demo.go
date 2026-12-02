package vless

import (
	"context"
	"math/rand"
	"time"
)

// Демо-режим: выдуманные серверы и задержки, ничего не запускается.

var demoNames = []string{"🇳🇱 Нидерланды", "🇳🇱 Нидерланды 1 🔗", "🇳🇱 Нидерланды 2 🔗", "🇫🇮 Финляндия", "🇩🇪 Германия", "🇩🇪 Германия ИИ", "🇫🇷 Франция", "🇩🇰 Дания 🔗 (ИИ)🤖", "🇳🇱 Белый список NEW"}

// SetDemo включает демо-режим.
func (e *Engine) SetDemo() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.demo = true
	e.servers = nil
	for i, n := range demoNames {
		e.servers = append(e.servers, Server{Tag: n, Host: "demo" + string(rune('a'+i)) + ".example.net", Port: 443, Security: "reality"})
	}
	e.st = Status{Running: true, Listen: "192.168.0.1:1080", SubAt: time.Now().Add(-2 * time.Hour).Unix(),
		StartedAt: time.Now().Add(-26 * time.Hour).Unix(), Excluded: []string{"🇺🇸 США ❌", "🇷🇺 Россия", "🇳🇱 Нидерланды ВЕДУТСЯ РАБОТЫ"}, Skipped: []string{}}
	e.subInfo = &SubInfo{Title: "Demo VPN", Announce: "💚 Перед подключением обновите подписку и выберите локацию с наименьшей задержкой 💚",
		Support: "https://t.me/example_support", Download: 38 << 30, Upload: 2 << 30, Total: 200 << 30,
		Expire: time.Now().Add(23*24*time.Hour + 5*time.Hour).Unix(), HasUsage: true, At: time.Now().Unix()}
	e.demoTest()
}

func (e *Engine) demoTest() {
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	now := time.Now().Unix()
	for i := range e.servers {
		e.servers[i].Delay, e.servers[i].Tested = 60+r.Intn(240), now
		if i == 6 {
			e.servers[i].Delay = 0 // один не отвечает
		}
	}
}

func (e *Engine) demoStatus() Status {
	st := e.st
	st.Enabled, st.HasSub = true, true
	st.Servers = append([]Server{}, e.servers...)
	st.Mode = "auto"
	if e.demoSel != "" {
		st.Mode, st.Now = e.demoSel, e.demoSel
	} else {
		best := 0
		for i, s := range st.Servers {
			if s.Delay > 0 && (st.Servers[best].Delay == 0 || s.Delay < st.Servers[best].Delay) {
				best = i
			}
		}
		st.Now = st.Servers[best].Tag
	}
	st.Excluded = append([]string{}, st.Excluded...)
	if e.subInfo != nil {
		si := *e.subInfo
		st.SubInfo = &si
	}
	return st
}

func (e *Engine) demoRun(ctx context.Context) {
	<-ctx.Done()
}
