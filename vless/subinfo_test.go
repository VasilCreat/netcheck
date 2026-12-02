package vless

import (
	"net/http"
	"testing"
)

func TestParseSubInfo(t *testing.T) {
	h := http.Header{}
	h.Set("Profile-Title", "base64:S290aUtleQ==")
	h.Set("Announce", "hello")
	h.Set("Subscription-Userinfo", "upload=0; download=66903; total=0; expire=1812686400")
	h.Set("Support-Url", "https://t.me/kotikey_support")
	s := parseSubInfo(h)
	if s == nil || s.Title != "KotiKey" || s.Download != 66903 || s.Expire != 1812686400 || s.Total != 0 || !s.HasUsage || s.Support == "" {
		t.Fatalf("%+v", s)
	}
	h2 := http.Header{}
	h2.Set("Support-Url", "javascript:alert(1)")
	if parseSubInfo(h2) != nil {
		t.Fatal("должно быть пусто")
	}
}
