package applet

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

func TestAPIPeers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake zerotier-cli is a /bin/sh script")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "args.log")
	zt := filepath.Join(dir, "zerotier-one")
	script := `#!/bin/sh
printf '%s\n' "$*" >> ` + logPath + `
case "$*" in
  *listpeers*)
    echo '[{"address":"d1e2f3a4b5","versionMajor":1,"versionMinor":4,"versionRev":6,"paths":[{"address":"1.2.3.4/9993","active":true,"preferred":true,"lastSend":1000,"lastReceive":2000}],"latency":12,"role":"LEAF"},{"address":"a1a2a3a4a5","versionMajor":-1,"paths":[],"latency":-1,"role":"PLANET"}]'
    ;;
  *) echo '{}' ;;
esac
`
	if err := os.WriteFile(zt, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake zt: %v", err)
	}
	app := NewApp(Options{
		Listen:     "127.0.0.1:0",
		DataDir:    dir,
		RuntimeDir: dir,
		LanIP:      "192.168.5.1",
		LanBridge:  "br0",
		PkgDir:     dir,
		ZTBinary:   zt,
		Hooks:      false,
	}, log.New(io.Discard, "", 0))
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	var body struct {
		OK        bool         `json:"ok"`
		Peers     []ZTPeerView `json:"peers"`
		UpdatedAt string       `json:"updated_at"`
	}
	for i := 0; i < 2; i++ {
		resp, err := http.Get(srv.URL + "/api/peers")
		if err != nil {
			t.Fatalf("get peers: %v", err)
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || !body.OK {
			t.Fatalf("peers response code=%d err=%v body=%+v", resp.StatusCode, err, body)
		}
		if body.UpdatedAt == "" {
			t.Fatalf("updated_at missing")
		}
		if len(body.Peers) != 2 || body.Peers[0].Address != "a1a2a3a4a5" || body.Peers[0].Role != "PLANET" {
			t.Fatalf("unexpected peers: %+v", body.Peers)
		}
		if p := body.Peers[0]; p.Link != "RELAY" || p.Version != "-" || p.LastTX != -1 || p.Path != "-" {
			t.Fatalf("unexpected planet row: %+v", p)
		}
		if p := body.Peers[1]; p.Role != "LEAF" || p.Version != "1.4.6" || p.Link != "DIRECT" ||
			p.Path != "1.2.3.4/9993" || p.LastTX <= 0 || p.LastRX <= 0 || p.Latency != 12 {
			t.Fatalf("unexpected leaf row: %+v", p)
		}
	}
	// Every request must query the kernel fresh (no cached peer list).
	calls, _ := os.ReadFile(logPath)
	if n := strings.Count(string(calls), "listpeers"); n != 2 {
		t.Fatalf("expected 2 fresh listpeers calls, log=%q", calls)
	}

	// Non-GET is rejected.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/peers", strings.NewReader(""))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post peers: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/peers = %d, want 405", resp.StatusCode)
	}

	// Kernel binary missing -> 503 with a readable error.
	broken := NewApp(Options{
		Listen: "127.0.0.1:0", DataDir: dir, RuntimeDir: dir,
		LanIP: "192.168.5.1", LanBridge: "br0", PkgDir: dir,
		ZTBinary: filepath.Join(dir, "does-not-exist"),
	}, log.New(io.Discard, "", 0))
	bsrv := httptest.NewServer(broken.Handler())
	defer bsrv.Close()
	bresp, err := http.Get(bsrv.URL + "/api/peers")
	if err != nil {
		t.Fatalf("get peers (broken): %v", err)
	}
	var bbody map[string]any
	_ = json.NewDecoder(bresp.Body).Decode(&bbody)
	bresp.Body.Close()
	if bresp.StatusCode != http.StatusServiceUnavailable || bbody["ok"] != false {
		t.Fatalf("broken peers code=%d body=%+v", bresp.StatusCode, bbody)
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
