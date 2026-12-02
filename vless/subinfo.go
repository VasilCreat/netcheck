package vless

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SubInfo — что подписка сообщает о себе в заголовках ответа (1.9.3):
// название, срок, трафик, объявление провайдера, ссылка на поддержку.
type SubInfo struct {
	Title    string `json:"title,omitempty"`
	Announce string `json:"announce,omitempty"`
	Support  string `json:"support,omitempty"`
	Page     string `json:"page,omitempty"` // Profile-Web-Page-Url — личный кабинет
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`  // 0 — без лимита
	Expire   int64  `json:"expire"` // unix; 0 — бессрочно
	HasUsage bool   `json:"has_usage"`
	At       int64  `json:"at"` // когда получено
}

func (s *SubInfo) empty() bool {
	return s == nil || (s.Title == "" && s.Announce == "" && s.Support == "" && s.Page == "" && !s.HasUsage)
}

func hdr(h http.Header, name string) string {
	v := strings.TrimSpace(h.Get(name))
	if d := decodeB64Header(v); d != "" {
		v = d
	}
	return strings.TrimSpace(v)
}

// parseSubInfo — заголовки Profile-Title, Announce, Support-Url,
// Profile-Web-Page-Url, Subscription-Userinfo.
func parseSubInfo(h http.Header) *SubInfo {
	s := &SubInfo{
		Title:    trim(hdr(h, "Profile-Title"), 80),
		Announce: trim(hdr(h, "Announce"), 500),
		Support:  safeURL(hdr(h, "Support-Url")),
		Page:     safeURL(hdr(h, "Profile-Web-Page-Url")),
		At:       time.Now().Unix(),
	}
	if u := hdr(h, "Subscription-Userinfo"); u != "" {
		for _, p := range strings.Split(u, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if !ok {
				continue
			}
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || n < 0 {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "upload":
				s.Upload, s.HasUsage = int64(n), true
			case "download":
				s.Download, s.HasUsage = int64(n), true
			case "total":
				s.Total, s.HasUsage = int64(n), true
			case "expire":
				s.Expire, s.HasUsage = int64(n), true
			}
		}
	}
	if s.empty() {
		return nil
	}
	return s
}

// safeURL — только http(s) и tg-ссылки, чтобы в панель не попало что-то лишнее.
func safeURL(u string) string {
	l := strings.ToLower(u)
	if strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "tg://") {
		return trim(u, 300)
	}
	return ""
}

func (e *Engine) subInfoPath() string { return filepath.Join(e.dir, "subinfo.json") }

func (e *Engine) loadSubInfo() {
	b, err := os.ReadFile(e.subInfoPath())
	if err != nil {
		return
	}
	var s SubInfo
	if json.Unmarshal(b, &s) == nil && !s.empty() {
		e.subInfo = &s
	}
}

func (e *Engine) setSubInfo(s *SubInfo) {
	if s == nil {
		return
	}
	e.mu.Lock()
	e.subInfo = s
	e.mu.Unlock()
	b, _ := json.Marshal(s)
	os.WriteFile(e.subInfoPath(), b, 0o600)
}

// SubInfo — последние сведения о подписке (nil — подписка о себе ничего не сообщает).
func (e *Engine) SubInfo() *SubInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.subInfo == nil {
		return nil
	}
	c := *e.subInfo
	return &c
}

// ClearSubInfo — подписку удалили из настроек.
func (e *Engine) ClearSubInfo() {
	e.mu.Lock()
	e.subInfo = nil
	e.mu.Unlock()
	os.Remove(e.subInfoPath())
}
