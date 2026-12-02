//go:build !sms

package vless

import (
	"encoding/json"
	"testing"
)

func TestPins(t *testing.T) {
	links := []string{
		"vless://11111111-2222-3333-4444-555555555555@192.0.2.1:9443?security=none&type=tcp#NL fast",
		"vless://11111111-2222-3333-4444-555555555555@192.0.2.2:9443?security=none&type=tcp#🇳🇱 Нидерланды (ИИ) 🤖",
		"vless://11111111-2222-3333-4444-555555555555@192.0.2.3:9443?security=none&type=tcp#🇩🇪 Германия (ИИ)",
	}
	tags := []string{"NL fast", "🇳🇱 Нидерланды (ИИ) 🤖", "🇩🇪 Германия (ИИ)"}
	if o, g := PinOutbound("t:NL fast", tags); o != "NL fast" || g != nil {
		t.Fatal("сервер по тегу")
	}
	if o, g := PinOutbound("m:ии", tags); o != "" || len(g) != 2 {
		t.Fatal("автовыбор по слову")
	}
	if HasWord("🇦🇹 Австрии", "ии") || !HasWord("🇳🇱 Нидерланды (ИИ) 🤖", "ии") || !HasWord("ИИ-2", "ии") {
		t.Fatal("слово целиком")
	}
	if o, _ := PinOutbound("t:нет такого", tags); o != "" {
		t.Fatal("пропавший сервер — как все")
	}
	c := Default()
	c.Pins = []Pin{{Name: "ai", Domains: []string{"openai.com", "chatgpt.com"}, Server: "m:ИИ"}, {Name: "tg", Nets: []string{"149.154.160.0/20"}, Server: "t:NL fast"}, {Name: "x", Domains: []string{"x.com"}, Server: "t:нет"}}
	conf, _, _, _, err := build(links, c, "127.0.0.1:18932", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	json.Unmarshal(conf, &v)
	r := v.Route.Rules
	if len(r) != 3 || r[0]["action"] != "sniff" || r[1]["outbound"] != "pin-1" || r[2]["outbound"] != "NL fast" {
		t.Fatalf("правила: %v", r)
	}
	found := false
	for _, o := range v.Outbounds {
		if o["tag"] == "pin-1" && o["type"] == "urltest" && len(o["outbounds"].([]any)) == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("нет группы автовыбора для «ИИ»")
	}
	e := &Engine{dir: t.TempDir()}
	if err := e.startLocked(conf); err != nil {
		t.Fatalf("sing-box не принял конфиг: %v", err)
	}
	e.stopLocked()
	// без наборов — правил нет (sniff не включается)
	conf, _, _, _, _ = build(links, Default(), "127.0.0.1:18933", t.TempDir())
	v.Route.Rules = nil
	json.Unmarshal(conf, &v)
	if len(v.Route.Rules) != 0 {
		t.Fatal("лишние правила")
	}
}
