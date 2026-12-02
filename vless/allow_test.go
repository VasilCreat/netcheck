//go:build !sms

package vless

import (
	"net"
	"testing"
	"time"
)

func TestAllowFromRule(t *testing.T) {
	if got := allowList("192.168.0.1, 10.0.0.0/8;bad"); len(got) != 2 || got[0] != "192.168.0.1/32" || got[1] != "10.0.0.0/8" {
		t.Fatalf("allowList: %v", got)
	}
	link := "vless://11111111-2222-3333-4444-555555555555@192.0.2.1:9443?security=none&type=tcp#test"
	c := Default()
	c.AllowFrom = "10.9.9.9"
	conf, _, _, _, err := build([]string{link}, c, "127.0.0.1:18931", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{dir: t.TempDir()}
	if err := e.startLocked(conf); err != nil {
		t.Fatalf("sing-box не принял правило: %v", err)
	}
	defer e.stopLocked()
	// чужой адрес (127.0.0.1) — соединение должно закрыться сразу
	cn, err := net.DialTimeout("tcp", "127.0.0.1:18931", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer cn.Close()
	cn.Write([]byte{5, 1, 0})
	cn.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 2)
	n, _ := cn.Read(b)
	// SOCKS-приветствие ещё может пройти; запрос CONNECT — отказ
	if n == 2 {
		cn.Write([]byte{5, 1, 0, 1, 1, 1, 1, 1, 0, 80})
		r := make([]byte, 10)
		n2, _ := cn.Read(r)
		if n2 >= 2 && r[1] == 0 {
			t.Fatalf("чужой адрес пропущен: %v", r[:n2])
		}
	}
}

func TestMaskSub(t *testing.T) {
	if m := MaskSub("https://connect.example.pro/AbCdEf123"); m != "https://connect.example.pro/***" {
		t.Fatal(m)
	}
	err := maskSubErr(errString(`Get "https://connect.example.pro/AbCdEf123": dial tcp: timeout`), "https://connect.example.pro/AbCdEf123")
	if err.Error() != `Get "https://connect.example.pro/***": dial tcp: timeout` {
		t.Fatal(err)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
