package applet

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testEndpoint struct {
	v4   string // dotted quad, or empty for IPv6
	v6   string
	port uint16
}

type testRoot struct {
	addr [5]byte
	eps  []testEndpoint
}

// buildPlanet synthesizes a structurally valid ZeroTier planet (World) file.
func buildPlanet(id, ts uint64, roots []testRoot) []byte {
	var b bytes.Buffer
	b.WriteByte(worldTypePlanet)
	_ = binary.Write(&b, binary.BigEndian, id)
	_ = binary.Write(&b, binary.BigEndian, ts)
	b.Write(bytes.Repeat([]byte{0xAB}, 64)) // updatesMustBeSignedBy
	b.Write(bytes.Repeat([]byte{0xCD}, 96)) // signature
	b.WriteByte(byte(len(roots)))
	for _, r := range roots {
		b.Write(r.addr[:])
		b.WriteByte(0)                          // identity type: C25519
		b.Write(bytes.Repeat([]byte{0x11}, 64)) // public key set
		b.WriteByte(0)                          // no private key
		b.WriteByte(byte(len(r.eps)))
		for _, ep := range r.eps {
			if ep.v4 != "" {
				b.WriteByte(0x04)
				b.Write(net.ParseIP(ep.v4).To4())
			} else {
				b.WriteByte(0x06)
				b.Write(net.ParseIP(ep.v6).To16())
			}
			_ = binary.Write(&b, binary.BigEndian, ep.port)
		}
	}
	return b.Bytes()
}

func syntheticPlanet() []byte {
	return buildPlanet(0x1122334455667788, 1700000000123, []testRoot{
		{
			addr: [5]byte{0x12, 0x34, 0x56, 0x78, 0x9a},
			eps: []testEndpoint{
				{v4: "203.0.113.5", port: 9993},
				{v6: "2001:db8::1", port: 443},
			},
		},
	})
}

func TestParsePlanetEarthFixture(t *testing.T) {
	raw, err := hex.DecodeString(strings.TrimSpace(earthPlanetHex))
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	info, err := ParsePlanet(raw)
	if err != nil {
		t.Fatalf("parse earth: %v", err)
	}
	if info.Type != worldTypePlanet || info.Size != len(raw) {
		t.Fatalf("unexpected header: %+v", info)
	}
	if info.WorldID != "0000000008eac90a" || info.worldID != earthWorldID {
		t.Fatalf("world id = %q raw=%x", info.WorldID, info.worldID)
	}
	if info.Timestamp != earthWorldTimestamp {
		t.Fatalf("timestamp = %d", info.Timestamp)
	}
	if len(info.Roots) != 4 {
		t.Fatalf("want 4 roots, got %d", len(info.Roots))
	}
	r0 := info.Roots[0]
	if r0.Address != "3a46f1bf30" {
		t.Errorf("root0 address = %q", r0.Address)
	}
	joined := strings.Join(r0.Endpoints, ",")
	for _, want := range []string{"185.180.13.82/9993", "[2a02:6ea0:c815::]/9993", "185.180.13.82/443", "[2a02:6ea0:c815::]/443"} {
		if !strings.Contains(joined, want) {
			t.Errorf("root0 endpoints %q missing %q", joined, want)
		}
	}
	for i, r := range info.Roots {
		if len(r.Endpoints) == 0 {
			t.Errorf("root %d has no endpoints", i)
		}
	}
}

func TestParsePlanetSynthetic(t *testing.T) {
	info, err := ParsePlanet(syntheticPlanet())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if info.WorldID != "1122334455667788" || info.Timestamp != 1700000000123 {
		t.Fatalf("unexpected id/ts: %+v", info)
	}
	if len(info.Roots) != 1 || info.Roots[0].Address != "123456789a" {
		t.Fatalf("unexpected roots: %+v", info.Roots)
	}
	eps := info.Roots[0].Endpoints
	if len(eps) != 2 || eps[0] != "203.0.113.5/9993" || eps[1] != "[2001:db8::1]/443" {
		t.Fatalf("unexpected endpoints: %v", eps)
	}
}

func TestParsePlanetRejects(t *testing.T) {
	good := syntheticPlanet()

	moon := append([]byte(nil), good...)
	moon[0] = worldTypeMoon
	badType := append([]byte(nil), good...)
	badType[0] = 7

	fiveRoots := make([]testRoot, 5)
	for i := range fiveRoots {
		fiveRoots[i] = testRoot{addr: [5]byte{byte(i + 1)}}
	}
	tooManyEps := make([]testEndpoint, worldMaxEndpointsPerRoot+1)
	for i := range tooManyEps {
		tooManyEps[i] = testEndpoint{v4: "203.0.113.9", port: 9993}
	}

	// Layout offsets inside the first root identity.
	rootStart := worldHeaderLen + 1
	typeOff := rootStart + identityAddrLen
	privOff := rootStart + identityAddrLen + 1 + identityPubKey
	badIdentType := append([]byte(nil), good...)
	badIdentType[typeOff] = 1
	withPriv := append([]byte(nil), good...)
	withPriv[privOff] = 64

	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"empty", nil, "为空"},
		{"too short", good[:10], "不完整"},
		{"moon", moon, "moon"},
		{"unknown type", badType, "不是 ZeroTier planet"},
		{"too many roots", buildPlanet(1, 2, fiveRoots), "上限"},
		{"too many endpoints", buildPlanet(1, 2, []testRoot{{addr: [5]byte{1}, eps: tooManyEps}}), "上限"},
		{"truncated", good[:len(good)-3], "截断"},
		{"trailing garbage", append(append([]byte(nil), good...), 0x00), "多余"},
		{"identity type", badIdentType, "身份类型"},
		{"private key embedded", withPriv, "私钥"},
		{"oversize", bytes.Repeat([]byte{1}, planetMaxSize+1), "过大"},
	}
	for _, c := range cases {
		_, err := ParsePlanet(c.in)
		if err == nil {
			t.Errorf("%s: expected error", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not contain %q", c.name, err.Error(), c.want)
		}
	}
}

func TestSyncPlanetLifecycle(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	home := filepath.Join(root, "home")

	// No uploaded planet: no-op, home is not even created.
	info, changed, err := SyncPlanet(dataDir, home)
	if err != nil || changed || info != nil {
		t.Fatalf("no source: info=%v changed=%v err=%v", info, changed, err)
	}
	if _, statErr := os.Stat(home); !os.IsNotExist(statErr) {
		t.Fatalf("home dir must not be created without a planet")
	}

	p1 := syntheticPlanet()
	saved, err := SavePlanet(dataDir, p1)
	if err != nil || saved.WorldID != "1122334455667788" {
		t.Fatalf("save: info=%+v err=%v", saved, err)
	}
	if mode := fileMode(t, PlanetPath(dataDir)); mode != 0o600 {
		t.Errorf("uploaded planet mode = %o, want 600", mode)
	}

	info, changed, err = SyncPlanet(dataDir, home)
	if err != nil || !changed || info == nil {
		t.Fatalf("first sync: info=%v changed=%v err=%v", info, changed, err)
	}
	got, err := os.ReadFile(PlanetHomePath(home))
	if err != nil || !bytes.Equal(got, p1) {
		t.Fatalf("home planet not copied: err=%v", err)
	}

	info, changed, err = SyncPlanet(dataDir, home)
	if err != nil || changed || info == nil {
		t.Fatalf("second sync must be a no-op: info=%v changed=%v err=%v", info, changed, err)
	}

	// A new upload replaces the home copy and reports a change (restart needed).
	p2 := buildPlanet(0x1122334455667788, 1700000000999, []testRoot{{addr: [5]byte{9}, eps: []testEndpoint{{v4: "198.51.100.7", port: 9993}}}})
	if _, err := SavePlanet(dataDir, p2); err != nil {
		t.Fatalf("save p2: %v", err)
	}
	info, changed, err = SyncPlanet(dataDir, home)
	if err != nil || !changed || info.Timestamp != 1700000000999 {
		t.Fatalf("update sync: info=%+v changed=%v err=%v", info, changed, err)
	}
	got, _ = os.ReadFile(PlanetHomePath(home))
	if !bytes.Equal(got, p2) {
		t.Fatalf("home planet not updated")
	}
}

func TestSavePlanetRejectsWithoutClobber(t *testing.T) {
	dir := t.TempDir()
	good := syntheticPlanet()
	if _, err := SavePlanet(dir, good); err != nil {
		t.Fatalf("save good: %v", err)
	}
	if _, err := SavePlanet(dir, []byte("not a planet")); err == nil {
		t.Fatal("expected error for invalid planet")
	}
	got, err := os.ReadFile(PlanetPath(dir))
	if err != nil || !bytes.Equal(got, good) {
		t.Fatalf("invalid upload clobbered stored planet: err=%v", err)
	}
	if _, err := os.Stat(PlanetPath(dir) + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temp file left behind")
	}
}

func TestRemovePlanet(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	home := filepath.Join(root, "home")
	if _, err := SavePlanet(dataDir, syntheticPlanet()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SyncPlanet(dataDir, home); err != nil {
		t.Fatal(err)
	}
	changed, err := RemovePlanet(dataDir, home)
	if err != nil || !changed {
		t.Fatalf("remove: changed=%v err=%v", changed, err)
	}
	for _, p := range []string{PlanetPath(dataDir), PlanetHomePath(home)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists", p)
		}
	}
	changed, err = RemovePlanet(dataDir, home)
	if err != nil || changed {
		t.Fatalf("second remove: changed=%v err=%v", changed, err)
	}
}

func TestLoadPlanetInfo(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	home := filepath.Join(root, "home")
	earth, _ := hex.DecodeString(strings.TrimSpace(earthPlanetHex))

	// Nothing configured.
	if info, src, err := LoadPlanetInfo(dataDir, home); info != nil || src != "" || err != nil {
		t.Fatalf("empty: info=%v src=%q err=%v", info, src, err)
	}

	// ZeroTier's own Earth copy in home is not a private planet.
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PlanetHomePath(home), earth, 0o600); err != nil {
		t.Fatal(err)
	}
	if info, src, err := LoadPlanetInfo(dataDir, home); info != nil || src != "" || err != nil {
		t.Fatalf("earth copy: info=%v src=%q err=%v", info, src, err)
	}

	// A manually placed private planet in home.
	manual := syntheticPlanet()
	if err := os.WriteFile(PlanetHomePath(home), manual, 0o600); err != nil {
		t.Fatal(err)
	}
	info, src, err := LoadPlanetInfo(dataDir, home)
	if err != nil || src != "manual" || info == nil || info.WorldID != "1122334455667788" {
		t.Fatalf("manual: info=%+v src=%q err=%v", info, src, err)
	}

	// An uploaded planet takes precedence and reports source "upload".
	if _, err := SavePlanet(dataDir, manual); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PlanetHomePath(home), earth, 0o600); err != nil {
		t.Fatal(err)
	}
	info, src, err = LoadPlanetInfo(dataDir, home)
	if err != nil || src != "upload" || info == nil {
		t.Fatalf("upload: info=%+v src=%q err=%v", info, src, err)
	}

	// A corrupt uploaded file is reported as an error with source "upload".
	if err := os.WriteFile(PlanetPath(dataDir), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, src, err = LoadPlanetInfo(dataDir, home)
	if err == nil || src != "upload" || info != nil {
		t.Fatalf("corrupt upload: info=%v src=%q err=%v", info, src, err)
	}
}

func TestBuildPlanetStatus(t *testing.T) {
	app := newTestApp(t)
	home := filepath.Join(app.opt.DataDir, "zerotier-one")
	earthInfo := ZTInfo{PlanetWorldID: earthWorldID, PlanetWorldTimestamp: earthWorldTimestamp}

	// Official Earth, nothing uploaded.
	ps := app.buildPlanetStatus(home, true, earthInfo)
	if ps.Configured || ps.Active || ps.KernelWorldID != "0000000008eac90a" || ps.KernelTimestamp != earthWorldTimestamp {
		t.Fatalf("earth status: %+v", ps)
	}

	// Uploaded planet, kernel still on Earth -> configured but not active.
	if _, err := SavePlanet(app.opt.DataDir, syntheticPlanet()); err != nil {
		t.Fatal(err)
	}
	ps = app.buildPlanetStatus(home, true, earthInfo)
	if !ps.Configured || ps.Source != "upload" || ps.Info == nil || ps.Active {
		t.Fatalf("stale kernel status: %+v", ps)
	}

	// Kernel reports the uploaded planet's id+timestamp -> active.
	kernel := ZTInfo{PlanetWorldID: 0x1122334455667788, PlanetWorldTimestamp: 1700000000123}
	ps = app.buildPlanetStatus(home, true, kernel)
	if !ps.Active {
		t.Fatalf("expected active, got %+v", ps)
	}

	// Same world id but different timestamp must NOT count as active.
	kernel.PlanetWorldTimestamp = 1700000000999
	if ps = app.buildPlanetStatus(home, true, kernel); ps.Active {
		t.Fatalf("timestamp mismatch must not be active: %+v", ps)
	}

	// Kernel not ready yet: no kernel fields, never active.
	ps = app.buildPlanetStatus(home, false, ZTInfo{})
	if ps.Active || ps.KernelWorldID != "" || !ps.Configured {
		t.Fatalf("not-ready status: %+v", ps)
	}
}

func TestPlanetStatusText(t *testing.T) {
	earth := planetStatusText(&PlanetStatus{KernelWorldID: "0000000008eac90a"})
	if !strings.Contains(earth, "官方 Earth") {
		t.Errorf("earth text = %q", earth)
	}
	priv := planetStatusText(&PlanetStatus{
		Configured: true, Source: "upload", Active: true,
		Info: &PlanetInfo{WorldID: "1122334455667788", Timestamp: 1700000000123,
			Roots: []PlanetRoot{{Address: "123456789a", Endpoints: []string{"203.0.113.5/9993"}}}},
	})
	for _, want := range []string{"私有 Planet", "1122334455667788", "已生效", "123456789a", "203.0.113.5/9993"} {
		if !strings.Contains(priv, want) {
			t.Errorf("private text %q missing %q", priv, want)
		}
	}
	pending := planetStatusText(&PlanetStatus{
		Configured: true, Source: "upload", KernelWorldID: "0000000008eac90a",
		Info: &PlanetInfo{WorldID: "1122334455667788", Timestamp: 1},
	})
	if !strings.Contains(pending, "未生效") {
		t.Errorf("pending text = %q", pending)
	}
	if planetStatusText(nil) != "" {
		t.Errorf("nil planet status must render empty")
	}
}

func TestAPIPlanetUploadStatusRestore(t *testing.T) {
	app := newTestApp(t)
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	home := filepath.Join(app.opt.DataDir, "zerotier-one")

	post := func(path string, body []byte) (*http.Response, map[string]any) {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/octet-stream", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("post %s: %v", path, err)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		return resp, out
	}

	// Invalid uploads are rejected.
	for i, bad := range [][]byte{[]byte("garbage"), {worldTypeMoon, 0, 0}} {
		resp, out := post("/api/planet", bad)
		if resp.StatusCode != http.StatusBadRequest || out["ok"] != false {
			t.Errorf("case %d: want 400, got %d %v", i, resp.StatusCode, out)
		}
	}
	if _, err := os.Stat(PlanetPath(app.opt.DataDir)); !os.IsNotExist(err) {
		t.Fatalf("invalid upload must not create a planet file")
	}

	// Oversize body -> 413.
	resp, _ := post("/api/planet", bytes.Repeat([]byte{1}, planetMaxSize+16))
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize: want 413, got %d", resp.StatusCode)
	}

	// Valid upload via the panel-prefixed path (as the panel reverse proxy sends it).
	good := syntheticPlanet()
	resp, out := post("/api/v1/rpkg-ui/zerotier/api/planet", good)
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("upload: code=%d body=%v", resp.StatusCode, out)
	}
	stored, err := os.ReadFile(PlanetPath(app.opt.DataDir))
	if err != nil || !bytes.Equal(stored, good) {
		t.Fatalf("planet not stored: err=%v", err)
	}
	// Upload itself must not request a restart; the supervisor syncs and restarts.
	select {
	case <-app.restartCh:
		t.Fatal("upload must not queue an explicit restart")
	default:
	}

	// Simulate the supervisor sync so the home copy exists too.
	if _, changed, err := SyncPlanet(app.opt.DataDir, home); err != nil || !changed {
		t.Fatalf("sync: changed=%v err=%v", changed, err)
	}

	// GET returns the status object (planet may be nil before reconcile, so just check shape).
	gresp, err := http.Get(srv.URL + "/api/planet")
	if err != nil {
		t.Fatalf("get planet: %v", err)
	}
	var gout map[string]json.RawMessage
	if err := json.NewDecoder(gresp.Body).Decode(&gout); err != nil || gresp.StatusCode != http.StatusOK {
		t.Fatalf("get planet code=%d err=%v", gresp.StatusCode, err)
	}
	gresp.Body.Close()
	if string(gout["ok"]) != "true" {
		t.Fatalf("get planet ok = %s", gout["ok"])
	}
	if _, has := gout["planet"]; !has {
		t.Fatalf("get planet missing planet field: %v", gout)
	}

	// DELETE removes both copies and asks the supervisor for a restart.
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/planet", nil)
	dresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	var dout map[string]any
	_ = json.NewDecoder(dresp.Body).Decode(&dout)
	dresp.Body.Close()
	if dresp.StatusCode != http.StatusOK || dout["ok"] != true || dout["removed"] != true {
		t.Fatalf("delete: code=%d body=%v", dresp.StatusCode, dout)
	}
	for _, p := range []string{PlanetPath(app.opt.DataDir), PlanetHomePath(home)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists after delete", p)
		}
	}
	select {
	case <-app.restartCh:
	default:
		t.Error("delete must queue a restart")
	}

	// Deleting again is harmless.
	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/api/planet", nil)
	dresp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete 2: %v", err)
	}
	dout = nil
	_ = json.NewDecoder(dresp.Body).Decode(&dout)
	dresp.Body.Close()
	if dresp.StatusCode != http.StatusOK || dout["removed"] != false {
		t.Fatalf("second delete: code=%d body=%v", dresp.StatusCode, dout)
	}

	// Unsupported method.
	req, _ = http.NewRequest(http.MethodPut, srv.URL+"/api/planet", nil)
	presp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	presp.Body.Close()
	if presp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("put: want 405, got %d", presp.StatusCode)
	}
}

func fileMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	return fi.Mode().Perm()
}
