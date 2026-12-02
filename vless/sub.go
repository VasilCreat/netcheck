package vless

import (
	"errors"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Подписка VLESS: скачать, разобрать ссылки vless://, собрать конфиг
// sing-box с автовыбором сервера (urltest).

// fetchSub скачивает подписку; via — адрес своего прокси (пусто — напрямую).
// Заголовки x-hwid и др. — как у мобильных клиентов: панели с ограничением
// устройств (Remnawave) без них отдают заглушку. info — что сказал сервер
// (для журнала отладки).
func fetchSub(u, ua, via, hwid string) (body, info string, si *SubInfo, err error) {
	var proxy func(*http.Request) (*url.URL, error)
	if via != "" {
		proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: via})
	}
	c := &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{Proxy: proxy,
		DialContext: (&net.Dialer{Timeout: 15 * time.Second}).DialContext, TLSHandshakeTimeout: 15 * time.Second}}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", "", nil, maskSubErr(err, u)
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "*/*")
	if hwid != "" {
		req.Header.Set("x-hwid", hwid)
		req.Header.Set("x-device-os", "Android")
		req.Header.Set("x-ver-os", "14")
		req.Header.Set("x-device-model", "Keenetic")
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", "", nil, maskSubErr(err, u)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", "", nil, err
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("HTTP %d", resp.StatusCode))
	for _, h := range []string{"Content-Type", "Profile-Title", "Announce", "Subscription-Userinfo", "Support-Url"} {
		if v := resp.Header.Get(h); v != "" {
			if dec := decodeB64Header(v); dec != "" {
				v = dec
			}
			if h == "Announce" { // в объявлении бывает номер аккаунта — в журнал не пишем
				v = fmt.Sprintf("(есть, %d симв.)", len([]rune(v)))
			}
			parts = append(parts, h+": "+trim(v, 120))
		}
	}
	info = strings.Join(parts, "; ")
	if resp.StatusCode != http.StatusOK {
		return "", info, nil, fmt.Errorf("подписка: HTTP %d", resp.StatusCode)
	}
	return string(b), info, parseSubInfo(resp.Header), nil
}

// decodeB64Header: заголовки панелей бывают вида «base64:…».
func decodeB64Header(v string) string {
	if !strings.HasPrefix(v, "base64:") {
		return ""
	}
	d, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v, "base64:"))
	if err != nil {
		return ""
	}
	return string(d)
}

func trim(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// isServerLine — строка, из которой может получиться сервер.
func isServerLine(l string) bool {
	return strings.HasPrefix(l, "vless://") || strings.HasPrefix(l, "sbjson:")
}

// sbJSONLines — подписка в формате sing-box (JSON): серверы VLESS как «sbjson:{…}».
func sbJSONLines(body string) []string {
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if json.Unmarshal([]byte(body), &cfg) != nil {
		return nil
	}
	var out []string
	for _, o := range cfg.Outbounds {
		if o["type"] != "vless" {
			continue
		}
		delete(o, "detour")
		delete(o, "domain_strategy")
		if b, err := json.Marshal(o); err == nil {
			out = append(out, "sbjson:"+string(b))
		}
	}
	return out
}

// subLinks — строки-ссылки из ответа подписки (обычный текст или base64).
func subLinks(body string) []string {
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "{") {
		return sbJSONLines(body)
	}
	if !strings.Contains(body, "://") {
		s := strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == ' ' {
				return -1
			}
			return r
		}, body)
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if d, err := enc.DecodeString(s); err == nil && strings.Contains(string(d), "://") {
				body = string(d)
				break
			}
		}
	}
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

type server struct {
	Tag     string
	Options map[string]any
}

// parseVLESS: vless://uuid@host:port?type=ws&security=reality&...#Имя
func parseVLESS(link string) (server, error) {
	if strings.HasPrefix(link, "sbjson:") {
		return parseSBJSON(strings.TrimPrefix(link, "sbjson:"))
	}
	u, err := url.Parse(link)
	if err != nil {
		return server{}, err
	}
	if u.Scheme != "vless" {
		return server{}, fmt.Errorf("не VLESS (%s)", u.Scheme)
	}
	q := u.Query()
	port, err := strconv.Atoi(u.Port())
	if err != nil || u.Hostname() == "" || u.User == nil {
		return server{}, fmt.Errorf("неполная ссылка")
	}
	if ip := net.ParseIP(u.Hostname()); (ip != nil && (ip.IsUnspecified() || ip.IsLoopback())) || port <= 1 {
		return server{}, fmt.Errorf("заглушка вместо сервера (%s)", u.Host)
	}
	name, _ := url.PathUnescape(u.Fragment)
	if name == "" {
		name = u.Host
	}
	o := map[string]any{"type": "vless", "server": u.Hostname(), "server_port": port, "uuid": u.User.Username()}
	if f := q.Get("flow"); f != "" {
		o["flow"] = f
	}
	sec := q.Get("security")
	sni := q.Get("sni")
	if sni == "" {
		sni = q.Get("peer")
	}
	host := q.Get("host")
	if sec == "tls" || sec == "reality" {
		t := map[string]any{"enabled": true}
		if sni == "" && host != "" {
			sni = host
		}
		if sni == "" {
			sni = u.Hostname()
		}
		t["server_name"] = sni
		if q.Get("allowInsecure") == "1" || q.Get("insecure") == "1" {
			t["insecure"] = true
		}
		if a := q.Get("alpn"); a != "" {
			t["alpn"] = strings.Split(a, ",")
		}
		fp := q.Get("fp")
		if sec == "reality" && fp == "" {
			fp = "chrome" // Reality без uTLS не работает
		}
		if fp != "" {
			t["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if sec == "reality" {
			pbk := q.Get("pbk")
			if pbk == "" {
				return server{}, fmt.Errorf("Reality без pbk")
			}
			t["reality"] = map[string]any{"enabled": true, "public_key": pbk, "short_id": q.Get("sid")}
		}
		o["tls"] = t
	}
	switch tp := q.Get("type"); tp {
	case "", "tcp", "raw":
		if q.Get("headerType") == "http" {
			o["transport"] = map[string]any{"type": "http", "host": splitNonEmpty(host), "path": q.Get("path")}
		}
	case "ws":
		tr := map[string]any{"type": "ws", "path": orDefault(q.Get("path"), "/")}
		if host != "" {
			tr["headers"] = map[string]any{"Host": host}
		}
		if ed := q.Get("ed"); ed != "" {
			if n, err := strconv.Atoi(ed); err == nil {
				tr["max_early_data"] = n
				tr["early_data_header_name"] = "Sec-WebSocket-Protocol"
			}
		}
		o["transport"] = tr
	case "grpc":
		o["transport"] = map[string]any{"type": "grpc", "service_name": q.Get("serviceName")}
	case "httpupgrade":
		tr := map[string]any{"type": "httpupgrade", "path": orDefault(q.Get("path"), "/")}
		if host != "" {
			tr["host"] = host
		}
		o["transport"] = tr
	case "http", "h2":
		o["transport"] = map[string]any{"type": "http", "host": splitNonEmpty(host), "path": q.Get("path")}
	default:
		return server{}, fmt.Errorf("транспорт %q не поддерживается в мини-версии", tp)
	}
	o["packet_encoding"] = "xudp"
	return server{Tag: name, Options: o}, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func splitNonEmpty(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// parseSBJSON — сервер VLESS, уже описанный в формате sing-box.
func parseSBJSON(js string) (server, error) {
	var o map[string]any
	if err := json.Unmarshal([]byte(js), &o); err != nil {
		return server{}, err
	}
	host, _ := o["server"].(string)
	pf, _ := o["server_port"].(float64)
	port := int(pf)
	if ip := net.ParseIP(host); host == "" || (ip != nil && (ip.IsUnspecified() || ip.IsLoopback())) || port <= 1 {
		return server{}, fmt.Errorf("заглушка вместо сервера (%s:%d)", host, port)
	}
	o["server_port"] = port
	tag, _ := o["tag"].(string)
	if tag == "" {
		tag = host
	}
	delete(o, "tag")
	return server{Tag: tag, Options: o}, nil
}

// MaskSub — ссылка подписки без секретной части: «https://host/***» (1.18.8).
// В ошибках net/http ссылка попадает целиком, а в ней ключ доступа.
func MaskSub(u string) string {
	x, err := url.Parse(strings.TrimSpace(u))
	if err != nil || x.Host == "" {
		return "***"
	}
	return x.Scheme + "://" + x.Host + "/***"
}

func maskSubErr(err error, u string) error {
	if err == nil || u == "" {
		return err
	}
	t := err.Error()
	if x, e := url.Parse(u); e == nil {
		t = strings.ReplaceAll(t, x.String(), MaskSub(u))
	}
	t = strings.ReplaceAll(t, u, MaskSub(u))
	return errors.New(t)
}
