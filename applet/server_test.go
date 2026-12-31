package applet

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	return NewApp(Options{
		Listen:     "127.0.0.1:0",
		DataDir:    dir,
		RuntimeDir: dir,
		LanIP:      "192.168.5.1",
		LanBridge:  "br0",
		PkgDir:     dir,
		ZTBinary:   "zerotier-one",
		Hooks:      false,
	}, log.New(io.Discard, "", 0))
}

func TestAPIHealthAndStatus(t *testing.T) {
	app := newTestApp(t)
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil || health["ok"] != true {
		t.Fatalf("health body = %v err=%v", health, err)
	}

	// Both bare and panel-prefixed paths must work.
	for _, path := range []string{"/api/status", "/api/v1/rpkg-ui/zerotier/api/status"} {
		sres, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("status %s: %v", path, err)
		}
		var st StatusSnapshot
		err = json.NewDecoder(sres.Body).Decode(&st)
		sres.Body.Close()
		if err != nil || sres.StatusCode != http.StatusOK {
			t.Fatalf("status %s code=%d err=%v", path, sres.StatusCode, err)
		}
		if st.Settings.PrimaryPort != 9993 || len(st.Networks) != 0 {
			t.Fatalf("unexpected default status: %+v", st)
		}
	}
}

func TestAPISettingsRoundTrip(t *testing.T) {
	app := newTestApp(t)
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	body := `{"networks":[" 8056C2E21C000001 "],"primary_port":9994,"allow_managed":true,"allow_global":false,"allow_default":false,"allow_dns":false,"policy_routing":true,"lan_masquerade":true,"lan_access_masq":false}`
	resp, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post settings: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("post settings code=%d body=%s", resp.StatusCode, raw)
	}
	got := app.Settings()
	if len(got.Networks) != 1 || got.Networks[0] != "8056c2e21c000001" || got.PrimaryPort != 9994 || !got.LanMasquerade || got.LanAccessMasq {
		t.Fatalf("settings not applied: %+v", got)
	}
	persisted, err := LoadSettings(app.opt.DataDir)
	if err != nil || len(persisted.Networks) != 1 || persisted.PrimaryPort != 9994 {
		t.Fatalf("settings not persisted: %+v err=%v", persisted, err)
	}
}

func TestAPISettingsRejectsInvalid(t *testing.T) {
	app := newTestApp(t)
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	cases := []string{
		`{"networks":["not-a-network"],"primary_port":9993,"allow_managed":true,"allow_global":false,"allow_default":false,"allow_dns":false,"policy_routing":true,"lan_masquerade":false}`,
		`{"networks":[],"primary_port":80,"allow_managed":true,"allow_global":false,"allow_default":false,"allow_dns":false,"policy_routing":true,"lan_masquerade":false}`,
		`{"networks":[],"unknown_field":true}`,
		`not json`,
	}
	for i, body := range cases {
		resp, err := http.Post(srv.URL+"/api/settings", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("case %d: want 400, got %d", i, resp.StatusCode)
		}
	}
}

func TestStaticFilesServed(t *testing.T) {
	app := newTestApp(t)
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	for _, c := range []struct {
		path string
		want string
	}{
		{"/", "text/html"},
		{"/app.js", "javascript"},
		{"/style.css", "text/css"},
		{"/api/v1/rpkg-ui/zerotier/", "text/html"},
	} {
		resp, err := http.Get(srv.URL + c.path)
		if err != nil {
			t.Fatalf("get %s: %v", c.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), c.want) {
			t.Errorf("get %s: code=%d type=%q", c.path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}
