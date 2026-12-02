package vless

// Настройки и состояние VLESS — общие для всех редакций (в «Трафик SMS»
// нет самого sing-box, но config.json и панель знают эти поля).

// Conf — настройки (config.json → "vless").
type Conf struct {
	Enabled      bool   `json:"enabled"`
	Sub          string `json:"subscription"`         // ссылка на подписку
	Exclude      string `json:"exclude"`              // не брать серверы с такими названиями (регулярное выражение)
	Listen       string `json:"listen"`               // адрес входа; пусто — IP роутера в домашней сети
	Port         int    `json:"port"`                 // порт входа SOCKS5/HTTP
	User         string `json:"user"`                 // логин входа (пусто — без пароля)
	Pass         string `json:"pass"`                 //
	RefreshHours int    `json:"refresh_hours"`        // как часто обновлять подписку
	TestURL      string `json:"test_url"`             // адрес проверки серверов
	TestMin      int    `json:"test_min"`             // как часто проверять серверы, минут
	Selected     string `json:"selected"`             // выбранный вручную сервер; пусто — автовыбор
	UA           string `json:"user_agent"`           // пусто — подобрать самому
	Debug        bool   `json:"debug"`                // подробный журнал sing-box (для отладки)
	Links        string `json:"links"`                // ссылки vless:// вручную — если подписки нет или она не отдаёт серверы
	ExcludeSet   bool   `json:"exclude_set"`          // исключения сохранены пользователем (пустые — значит, так и задумано)
	AllowFrom    string `json:"allow_from,omitempty"` // 1.18.8: с каких адресов принимать (через запятую, IP или сеть); пусто — со всех
	Remote       string `json:"remote,omitempty"`     // 1.18.8: VLESS на другом устройстве — адрес входа шлюза «IP:порт»; пусто — на этом роутере
	RemoteAPI    string `json:"remote_api,omitempty"` // панель шлюза; пусто — http://IP:8090
	GuardOff     bool   `json:"guard_off,omitempty"`  // 1.18.9: защита от перегрузки выключена
	GuardCPU     int    `json:"guard_cpu,omitempty"`  // порог загрузки процессора, % (0 — 90)
	GuardSec     int    `json:"guard_sec,omitempty"`  // сколько секунд подряд (0 — 60)
	// 1.18.13: сервер для набора маршрутов: набор → "t:тег" (этот сервер) или "m:слово"
	// (автовыбор среди серверов, в названии которых есть слово); нет — как все
	SetServer map[string]string `json:"set_server,omitempty"`
	Pins      []Pin             `json:"-"` // собирает программа из SetServer и наборов
}

// Pin — трафик набора (по доменам — по имени сайта из TLS, по сетям — по адресу) через свой сервер.
type Pin struct {
	Name    string
	Domains []string
	Nets    []string
	Server  string // "t:тег" | "m:слово"
}

const DefaultExclude = `(?i)росси|russia|🇷🇺|❌|работы`

func Default() Conf {
	return Conf{Exclude: DefaultExclude, Port: 1080, RefreshHours: 6, TestURL: "https://www.gstatic.com/generate_204", TestMin: 3}
}

// Fix — значения по умолчанию для пустых полей; true — что-то поменялось.
func Fix(c *Conf) bool {
	d, ch := Default(), false
	if c.Port <= 0 || c.Port > 65535 {
		c.Port, ch = d.Port, true
	}
	if c.RefreshHours <= 0 {
		c.RefreshHours, ch = d.RefreshHours, true
	}
	if c.TestURL == "" {
		c.TestURL, ch = d.TestURL, true
	}
	if c.TestMin <= 0 {
		c.TestMin, ch = d.TestMin, true
	}
	if c.Exclude == "" && !c.ExcludeSet { // 1.9.0 при первом сохранении стирал исключения
		c.Exclude, ch = d.Exclude, true
	}
	if c.UA == "v2rayN/7.0" { // 1.9.0: было по умолчанию, но KotiKey отдаёт ему заглушку — теперь подбор
		c.UA, ch = "", true
	}
	return ch
}

type Server struct {
	Tag      string `json:"tag"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	Delay    int    `json:"delay"` // мс; 0 — не отвечает или ещё не проверен
	Tested   int64  `json:"tested,omitempty"`
	Down     bool   `json:"down,omitempty"` // проверка была, а этот сервер не ответил
}

type Status struct {
	Enabled    bool     `json:"enabled"`
	Running    bool     `json:"running"`
	Error      string   `json:"error,omitempty"`
	Listen     string   `json:"listen,omitempty"`
	Now        string   `json:"now,omitempty"` // через какой сервер идёт трафик сейчас
	Mode       string   `json:"mode"`          // auto | ручной выбор (тег)
	Servers    []Server `json:"servers"`
	Excluded   []string `json:"excluded"`
	Skipped    []string `json:"skipped"` // не поддерживаются мини-версией
	SubAt      int64    `json:"sub_at,omitempty"`
	SubError   string   `json:"sub_error,omitempty"`
	SubCached  bool     `json:"sub_cached,omitempty"` // работает по сохранённой копии
	StartedAt  int64    `json:"started_at,omitempty"`
	HasSub     bool     `json:"has_sub"`
	UA         string   `json:"ua,omitempty"`           // с каким User-Agent подписка отдала серверы
	AllDownFor int64    `json:"all_down_for,omitempty"` // сколько секунд не отвечает ни один сервер
	SubInfo    *SubInfo `json:"sub_info,omitempty"`     // что подписка сообщает о себе
}
