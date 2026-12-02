//go:build !sms

// Package vless — выход в интернет через серверы VLESS из подписки
// (урезанный sing-box: VLESS + Reality/TLS, автовыбор сервера, вход SOCKS5/HTTP).
// Keenetic подключается к нему встроенным «Прокси-клиентом», маршруты
// привязываются к этому подключению.
package vless

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"sync"
	"time"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/endpoint"
	"github.com/sagernet/sing-box/adapter/inbound"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/adapter/service"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/dns"
	"github.com/sagernet/sing-box/dns/transport"
	"github.com/sagernet/sing-box/dns/transport/local"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/block"
	"github.com/sagernet/sing-box/protocol/direct"
	"github.com/sagernet/sing-box/protocol/group"
	"github.com/sagernet/sing-box/protocol/http"
	"github.com/sagernet/sing-box/protocol/mixed"
	"github.com/sagernet/sing-box/protocol/socks"
	"github.com/sagernet/sing-box/protocol/vless"
	sjson "github.com/sagernet/sing/common/json"
	sservice "github.com/sagernet/sing/service"
)

type Engine struct {
	dir  string
	cfg  func() Conf
	Send func(down bool, text string) // уведомление «нет рабочих серверов / снова работает»

	mu       sync.Mutex
	inst     *box.Box
	cancel   context.CancelFunc
	history  *urltest.HistoryStorage
	confJSON []byte
	st       Status
	servers  []Server
	wake     chan string
	hwid     string
	downAt   time.Time
	downSent bool
	demo     bool
	demoSel  string
	subInfo  *SubInfo
	meter    meter
}

func New(dataDir string, cfg func() Conf) *Engine {
	d := filepath.Join(dataDir, "vless")
	os.MkdirAll(d, 0o700)
	e := &Engine{dir: d, cfg: cfg, wake: make(chan string, 4)}
	// постоянный идентификатор «устройства» для подписки (как у телефона)
	hp := filepath.Join(d, "hwid")
	if b, err := os.ReadFile(hp); err == nil && len(strings.TrimSpace(string(b))) >= 8 {
		e.hwid = strings.TrimSpace(string(b))
	} else {
		var r [8]byte
		rand.Read(r[:])
		e.hwid = fmt.Sprintf("%x", r)
		os.WriteFile(hp, []byte(e.hwid), 0o600)
	}
	e.loadSubInfo()
	return e
}

func registries() (*inbound.Registry, *outbound.Registry, *dns.TransportRegistry) {
	in := inbound.NewRegistry()
	socks.RegisterInbound(in)
	http.RegisterInbound(in)
	mixed.RegisterInbound(in)
	out := outbound.NewRegistry()
	direct.RegisterOutbound(out)
	block.RegisterOutbound(out)
	group.RegisterSelector(out)
	group.RegisterURLTest(out)
	vless.RegisterOutbound(out)
	d := dns.NewTransportRegistry()
	transport.RegisterUDP(d)
	transport.RegisterTCP(d)
	local.RegisterTransport(d)
	return in, out, d
}

// listenAddr — куда слушать: из настроек или IP роутера в домашней сети (br0).
// «localhost» прокси-клиент Keenetic не принимает.
func listenAddr(c Conf) string {
	if c.Listen != "" {
		return net.JoinHostPort(c.Listen, strconv.Itoa(c.Port))
	}
	for _, name := range []string{"br0", "br-lan"} {
		if ifc, err := net.InterfaceByName(name); err == nil {
			if addrs, err := ifc.Addrs(); err == nil {
				for _, a := range addrs {
					if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil {
						return net.JoinHostPort(ip.IP.String(), strconv.Itoa(c.Port))
					}
				}
			}
		}
	}
	return net.JoinHostPort("0.0.0.0", strconv.Itoa(c.Port))
}

// build — конфиг sing-box: вход mixed, выбор «select» → «auto» (urltest) или сервер.
func build(links []string, c Conf, listen, dir string) (conf []byte, servers []Server, excluded, skipped []string, err error) {
	var re *regexp.Regexp
	if c.Exclude != "" {
		if re, err = regexp.Compile(c.Exclude); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("исключения: %w", err)
		}
	}
	var outs []any
	var tags []string
	seen := map[string]int{}
	for _, l := range links {
		if !isServerLine(l) {
			if i := strings.Index(l, "://"); i > 0 && i < 12 {
				skipped = append(skipped, l[:i]+"://…")
			}
			continue
		}
		s, e := parseVLESS(l)
		if e != nil {
			skipped = append(skipped, e.Error())
			continue
		}
		if re != nil && re.MatchString(s.Tag) {
			excluded = append(excluded, s.Tag)
			continue
		}
		tag := s.Tag
		if n := seen[tag]; n > 0 {
			tag = fmt.Sprintf("%s #%d", tag, n+1)
		}
		seen[s.Tag]++
		s.Options["tag"] = tag
		if _, ok := s.Options["connect_timeout"]; !ok {
			s.Options["connect_timeout"] = "5s" // 1.18.9: зависший сервер не держит соединение минутами
		}
		outs = append(outs, s.Options)
		tags = append(tags, tag)
		sec := "none"
		if t, ok := s.Options["tls"].(map[string]any); ok {
			sec = "tls"
			if _, r := t["reality"]; r {
				sec = "reality"
			}
		}
		servers = append(servers, Server{Tag: tag, Host: fmt.Sprint(s.Options["server"]), Port: s.Options["server_port"].(int), Security: sec})
	}
	if len(tags) == 0 {
		return nil, nil, excluded, skipped, errors.New("в подписке нет подходящих серверов VLESS")
	}
	host, port, _ := net.SplitHostPort(listen)
	p, _ := strconv.Atoi(port)
	in := map[string]any{"type": "mixed", "tag": "in", "listen": host, "listen_port": p}
	if c.User != "" {
		in["users"] = []any{map[string]any{"username": c.User, "password": c.Pass}}
	}
	def := "auto"
	for _, t := range tags {
		if t == c.Selected {
			def = t
		}
	}
	all := append([]any{
		map[string]any{"type": "selector", "tag": "select", "outbounds": append([]string{"auto"}, tags...), "default": def, "interrupt_exist_connections": true},
		map[string]any{"type": "urltest", "tag": "auto", "outbounds": tags, "url": c.TestURL, "interval": fmt.Sprintf("%dm", c.TestMin), "tolerance": 50},
	}, outs...)
	all = append(all, map[string]any{"type": "direct", "tag": "direct"})
	route := map[string]any{"final": "select"}
	var rules []any
	if allow := allowList(c.AllowFrom); len(allow) > 0 {
		// чужим адресам — отказ: вход шлюза открыт только роутеру (1.18.8)
		rules = append(rules, map[string]any{"source_ip_cidr": allow, "invert": true, "action": "reject"})
	}
	// 1.18.13: наборы через свой сервер — имя сайта берётся из начала TLS (sniff)
	if pr, extra := pinRules(c, tags); len(pr) > 0 {
		rules = append(rules, map[string]any{"action": "sniff"})
		rules = append(rules, pr...)
		all = append(all, extra...)
	}
	if len(rules) > 0 {
		route["rules"] = rules
	}
	cfg := map[string]any{
		"log":       logConf(c, dir),
		"inbounds":  []any{in},
		"outbounds": all,
		"route":     route,
	}
	conf, err = json.MarshalIndent(cfg, "", "  ")
	return conf, servers, excluded, skipped, err
}

// PinOutbound — куда пойдёт набор: тег сервера, список серверов для автовыбора или "" (как все).
func PinOutbound(server string, tags []string) (tag string, group []string) {
	switch {
	case strings.HasPrefix(server, "t:"):
		for _, t := range tags {
			if t == server[2:] {
				return t, nil
			}
		}
	case strings.HasPrefix(server, "m:"):
		w := strings.ToLower(strings.TrimSpace(server[2:]))
		if w == "" {
			return "", nil
		}
		for _, t := range tags {
			if HasWord(t, w) {
				group = append(group, t)
			}
		}
		if len(group) == 1 {
			return group[0], nil
		}
		return "", group
	}
	return "", nil
}

// HasWord — в названии сервера есть слово w отдельно («(ИИ)», «ИИ-1»), а не внутри другого
// («Австрии»). Без учёта регистра.
func HasWord(tag, w string) bool {
	t, wr := []rune(strings.ToLower(tag)), []rune(strings.ToLower(w))
	letter := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	if len(wr) == 0 {
		return false
	}
	for i := 0; i+len(wr) <= len(t); i++ {
		if string(t[i:i+len(wr)]) != string(wr) {
			continue
		}
		if (i == 0 || !letter(t[i-1])) && (i+len(wr) == len(t) || !letter(t[i+len(wr)])) {
			return true
		}
	}
	return false
}

// pinRules — правила маршрутизации наборов и дополнительные группы автовыбора.
func pinRules(c Conf, tags []string) (rules, extra []any) {
	for i, p := range c.Pins {
		out, group := PinOutbound(p.Server, tags)
		if out == "" && len(group) > 1 {
			out = fmt.Sprintf("pin-%d", i+1)
			extra = append(extra, map[string]any{"type": "urltest", "tag": out, "outbounds": group, "url": c.TestURL, "interval": fmt.Sprintf("%dm", max(c.TestMin, 1)), "tolerance": 50})
		}
		if out == "" {
			continue
		}
		if len(p.Domains) > 0 {
			rules = append(rules, map[string]any{"domain_suffix": p.Domains, "outbound": out})
		}
		if len(p.Nets) > 0 {
			rules = append(rules, map[string]any{"ip_cidr": p.Nets, "outbound": out})
		}
	}
	return rules, extra
}

// allowList — «192.168.0.1, 10.0.0.0/8» → список сетей для sing-box.
func allowList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' }) {
		if _, n, err := net.ParseCIDR(f); err == nil {
			out = append(out, n.String())
		} else if ip := net.ParseIP(f); ip != nil {
			if ip.To4() != nil {
				out = append(out, ip.String()+"/32")
			} else {
				out = append(out, ip.String()+"/128")
			}
		}
	}
	return out
}

// logConf — журнал sing-box в файл data/vless/sing-box.log (виден во вкладке «Журнал»).
func logConf(c Conf, dir string) map[string]any {
	lvl := "warn"
	if c.Debug {
		lvl = "info"
	}
	return map[string]any{"level": lvl, "timestamp": true, "output": filepath.Join(dir, "sing-box.log")}
}

// LogPath — где журнал sing-box.
func (e *Engine) LogPath() string { return filepath.Join(e.dir, "sing-box.log") }

// ServerHosts — адреса серверов VLESS (их нельзя заворачивать в сам VLESS — будет петля).
func (e *Engine) ServerHosts() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []string{}
	for _, s := range e.servers {
		out = append(out, s.Host)
	}
	return out
}

func (e *Engine) startLocked(conf []byte) error {
	if fi, err := os.Stat(e.LogPath()); err == nil && fi.Size() > 512<<10 {
		os.Rename(e.LogPath(), e.LogPath()+".old")
	}
	in, out, d := registries()
	ctx := box.Context(context.Background(), in, out, endpoint.NewRegistry(), d, service.NewRegistry())
	hist := urltest.NewHistoryStorage()
	ctx = sservice.ContextWithPtr(ctx, hist)
	opts, err := sjson.UnmarshalExtendedContext[option.Options](ctx, conf)
	if err != nil {
		return fmt.Errorf("конфиг: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	b, err := box.New(box.Options{Context: ctx, Options: opts})
	if err != nil {
		cancel()
		return err
	}
	b.Router().AppendTracker(&e.meter)
	if err := b.Start(); err != nil {
		b.Close()
		cancel()
		return err
	}
	e.inst, e.cancel, e.history, e.confJSON = b, cancel, hist, conf
	e.st.StartedAt = time.Now().Unix()
	return nil
}

func (e *Engine) stopLocked() {
	if e.inst != nil {
		e.cancel()
		e.inst.Close()
		e.inst, e.cancel, e.history, e.confJSON = nil, nil, nil, nil
	}
}

// uaList — с какими User-Agent пробовать скачать подписку. Многие панели
// (Remnawave, Marzban) отдают «неизвестным» программам заглушку
// «App not supported» — тогда пробуем представиться другим клиентом.
func uaList(c Conf) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, u := range append([]string{c.UA}, "SFA/1.12.9 (sing-box 1.12.9; Android)", "v2RayTun/5.17.67", "Happ/3.7.0/Android", "Hiddify/2.5.7", "v2rayNG/1.10.6", "Streisand/1.6.43") {
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// usable — сколько настоящих серверов VLESS в ответе (без заглушек).
func usable(links []string) int {
	n := 0
	for _, l := range links {
		if isServerLine(l) {
			if _, err := parseVLESS(l); err == nil {
				n++
			}
		}
	}
	return n
}

// load — подписка: свежая (напрямую, потом через себя), иначе сохранённая копия.
func (e *Engine) load(c Conf) (links []string, cached bool, subErr error) {
	if c.Sub == "" { // ссылки вставлены вручную
		return subLinks(c.Links), false, nil
	}
	cache := filepath.Join(e.dir, "sub.cache")
	e.mu.Lock()
	running := e.inst != nil
	listen := e.st.Listen
	e.mu.Unlock()
	var err error
	for _, via := range []string{"", listen} {
		if via != "" && (!running || c.User != "") {
			break // через свой VLESS — только если он уже работает
		}
		for _, ua := range uaList(c) {
			body, info, si, ferr := fetchSub(c.Sub, ua, via, e.hwid)
			if ferr != nil {
				err = ferr
				log.Printf("vless: подписка (%s%s): %v [%s]", ua, viaNote(via), ferr, info)
				if info == "" {
					break // сеть — другой UA не поможет
				}
				continue
			}
			l := subLinks(body)
			n := usable(l)
			log.Printf("vless: подписка (%s%s): строк %d, серверов VLESS %d [%s]", ua, viaNote(via), len(l), n, info)
			if n == 0 {
				log.Printf("vless: ответ не содержит поддерживаемых серверов; содержимое скрыто")
			}
			if n > 0 {
				os.WriteFile(cache, []byte(body), 0o600)
				e.setSubInfo(si)
				e.mu.Lock()
				e.st.UA = ua
				e.mu.Unlock()
				return l, false, nil
			}
			err = errors.New("подписка не отдала серверов VLESS (провайдер прислал заглушку «App not supported» или пустой список)")
		}
		if err == nil {
			break
		}
	}
	if c.Links != "" { // подписка не отдала серверы — берём ссылки, вставленные вручную
		log.Printf("vless: беру ссылки, вставленные вручную")
		return subLinks(c.Links), false, err
	}
	old, e2 := os.ReadFile(cache)
	if e2 != nil {
		return nil, false, err
	}
	return subLinks(string(old)), true, err
}

// preview — начало ответа подписки без UUID (для журнала).
func preview(body string) string {
	l := subLinks(body)
	t := strings.Join(l, " | ")
	if t == "" {
		t = strings.TrimSpace(body)
	}
	t = uuidRe.ReplaceAllString(t, "<uuid>")
	return trim(t, 300)
}

var uuidRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func viaNote(via string) string {
	if via == "" {
		return ""
	}
	return ", через VLESS"
}

// apply — скачать подписку и (пере)запустить, если что-то поменялось.
func (e *Engine) apply(force bool) {
	c := e.cfg()
	e.mu.Lock()
	e.st.Enabled, e.st.HasSub = c.Enabled, c.Sub != "" || c.Links != ""
	if !c.Enabled || (c.Sub == "" && c.Links == "") {
		e.stopLocked()
		e.st.Running, e.st.Error, e.servers = false, "", nil
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	links, cached, subErr := e.load(c)
	listen := listenAddr(c)
	conf, servers, excl, skipped, err := build(links, c, listen, e.dir)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.SubCached = cached
	e.st.SubError = ""
	if subErr != nil {
		e.st.SubError = subErr.Error()
		log.Printf("vless: подписка: %v", subErr)
	}
	if !cached && subErr == nil {
		e.st.SubAt = time.Now().Unix()
	}
	e.st.Excluded, e.st.Skipped = nonNil(excl), nonNil(skipped)
	if err != nil {
		e.st.Error = err.Error()
		if links == nil && e.inst != nil {
			return // подписки нет совсем, но старый конфиг работает — не трогаем
		}
		e.stopLocked()
		e.st.Running = false
		return
	}
	if !force && e.inst != nil && string(conf) == string(e.confJSON) {
		return
	}
	e.stopLocked()
	e.st.Listen = listen
	if err := e.startLocked(conf); err != nil {
		e.st.Running, e.st.Error = false, err.Error()
		log.Printf("vless: запуск: %v", err)
		return
	}
	e.servers, e.st.Running, e.st.Error = servers, true, ""
	log.Printf("vless: работает, серверов %d, вход %s", len(servers), listen)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Run — основной цикл: запуск, обновление подписки, слежение за серверами.
func (e *Engine) Run(ctx context.Context) {
	if e.demo {
		e.demoRun(ctx)
		return
	}
	e.apply(false)
	lastSub := time.Now()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			e.mu.Lock()
			e.stopLocked()
			e.mu.Unlock()
			return
		case w := <-e.wake:
			e.apply(w == "force")
			lastSub = time.Now()
		case <-tick.C:
			c := e.cfg()
			if time.Since(lastSub) >= time.Duration(c.RefreshHours)*time.Hour {
				e.apply(false)
				lastSub = time.Now()
			}
			e.watch()
		}
	}
}

// Reload — настройки поменялись (или «Обновить подписку»).
func (e *Engine) Reload(force bool) {
	w := "soft"
	if force {
		w = "force"
	}
	select {
	case e.wake <- w:
	default:
	}
}

// watch — уведомить, если ни один сервер не отвечает дольше 5 минут.
func (e *Engine) watch() {
	st := e.Status()
	if !st.Running || len(st.Servers) == 0 {
		return
	}
	alive := false
	tested := false
	for _, s := range st.Servers {
		if s.Tested > 0 || s.Down {
			tested = true
		}
		if s.Delay > 0 {
			alive = true
		}
	}
	if !tested {
		return
	}
	e.mu.Lock()
	var send func(bool, string)
	var text string
	var down bool
	if alive {
		if e.downSent {
			send, text = e.Send, "🟢 VLESS снова работает: "+st.Now
		}
		e.downAt, e.downSent = time.Time{}, false
	} else {
		if e.downAt.IsZero() {
			e.downAt = time.Now()
		}
		if !e.downSent && time.Since(e.downAt) >= 5*time.Minute {
			e.downSent = true
			send, text, down = e.Send, "🔴 VLESS: ни один сервер не отвечает уже 5 минут — сайты из списка маршрутов не открываются", true
		}
	}
	e.mu.Unlock()
	if send != nil {
		send(down, text)
	}
}

// Status — состояние и задержки серверов.
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.demo {
		return e.demoStatus()
	}
	st := e.st
	c := e.cfg()
	st.Enabled, st.HasSub = c.Enabled, c.Sub != "" || c.Links != ""
	st.Mode = "auto"
	st.Servers = make([]Server, len(e.servers))
	copy(st.Servers, e.servers)
	if e.inst != nil {
		if o, ok := e.inst.Outbound().Outbound("select"); ok {
			if g, ok := o.(adapter.OutboundGroup); ok {
				if now := g.Now(); now != "auto" {
					st.Mode, st.Now = now, now
				}
			}
		}
		if st.Mode == "auto" {
			if o, ok := e.inst.Outbound().Outbound("auto"); ok {
				if g, ok := o.(adapter.OutboundGroup); ok {
					st.Now = g.Now()
				}
			}
		}
		any := false
		for i := range st.Servers {
			if h := e.history.LoadURLTestHistory(st.Servers[i].Tag); h != nil {
				st.Servers[i].Delay, st.Servers[i].Tested = int(h.Delay), h.Time.Unix()
				any = true
			}
		}
		if any || time.Since(time.Unix(e.st.StartedAt, 0)) > 90*time.Second {
			for i := range st.Servers {
				st.Servers[i].Down = st.Servers[i].Tested == 0
			}
		}
	}
	if !e.downAt.IsZero() {
		st.AllDownFor = int64(time.Since(e.downAt).Seconds())
	}
	if st.Excluded == nil {
		st.Excluded = []string{}
	}
	if st.Skipped == nil {
		st.Skipped = []string{}
	}
	if c.Sub != "" && e.subInfo != nil {
		si := *e.subInfo
		st.SubInfo = &si
	}
	return st
}

// TestNow — проверить все серверы сейчас (до ~15 с).
func (e *Engine) TestNow(ctx context.Context) error {
	e.mu.Lock()
	if e.demo {
		e.demoTest()
		e.mu.Unlock()
		return nil
	}
	inst := e.inst
	e.mu.Unlock()
	if inst == nil {
		return errors.New("VLESS не запущен")
	}
	o, ok := inst.Outbound().Outbound("auto")
	if !ok {
		return errors.New("нет группы автовыбора")
	}
	t, ok := o.(adapter.URLTestGroup)
	if !ok {
		return errors.New("нет группы автовыбора")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := t.URLTest(ctx)
	return err
}

// Select — выбрать сервер вручную ("" или "auto" — автовыбор). Возвращает итоговый выбор.
func (e *Engine) Select(tag string) error {
	if tag == "" {
		tag = "auto"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.demo {
		if tag == "auto" {
			tag = ""
		}
		e.demoSel = tag
		return nil
	}
	if e.inst == nil {
		return errors.New("VLESS не запущен")
	}
	o, ok := e.inst.Outbound().Outbound("select")
	if !ok {
		return errors.New("нет группы выбора")
	}
	s, ok := o.(interface{ SelectOutbound(string) bool })
	if !ok || !s.SelectOutbound(tag) {
		return errors.New("Такого сервера нет")
	}
	return nil
}

// Tags — список серверов (для проверки ручного выбора).
func (e *Engine) Tags() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.servers))
	for _, s := range e.servers {
		out = append(out, s.Tag)
	}
	sort.Strings(out)
	return out
}

// Stop — остановить (при выключении раздела).
func (e *Engine) Stop() {
	e.mu.Lock()
	e.stopLocked()
	e.st.Running = false
	e.mu.Unlock()
}
