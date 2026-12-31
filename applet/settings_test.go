package applet

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestValidatedNormalizesNetworks(t *testing.T) {
	in := DefaultSettings()
	in.Networks = []string{" 8056C2E21C000001 ", "8056c2e21c000001", "", "10c0ffee12345678"}
	out, err := in.Validated()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out.Networks) != 2 {
		t.Fatalf("want 2 networks, got %v", out.Networks)
	}
	if out.Networks[0] != "8056c2e21c000001" || out.Networks[1] != "10c0ffee12345678" {
		t.Fatalf("unexpected networks: %v", out.Networks)
	}
}

func TestValidatedRejectsBadNetwork(t *testing.T) {
	in := DefaultSettings()
	in.Networks = []string{"8056c2e21c00000"}
	if _, err := in.Validated(); err == nil {
		t.Fatal("expected error for short network id")
	}
	in.Networks = []string{"zzzzzzzzzzzzzzzz"}
	if _, err := in.Validated(); err == nil {
		t.Fatal("expected error for non-hex network id")
	}
}

func TestValidatedPort(t *testing.T) {
	in := DefaultSettings()
	in.PrimaryPort = 0
	out, err := in.Validated()
	if err != nil || out.PrimaryPort != 9993 {
		t.Fatalf("default port: out=%v err=%v", out.PrimaryPort, err)
	}
	in.PrimaryPort = 80
	if _, err := in.Validated(); err == nil {
		t.Fatal("expected error for low port")
	}
	in.PrimaryPort = 70000
	if _, err := in.Validated(); err == nil {
		t.Fatal("expected error for high port")
	}
}

func TestRenderLocalConf(t *testing.T) {
	s := DefaultSettings()
	s.AllowGlobal = true
	b, err := RenderLocalConf(s)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc map[string]map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, b)
	}
	st, ok := doc["settings"]
	if !ok {
		t.Fatalf("missing settings object: %s", b)
	}
	if st["primaryPort"] != float64(9993) {
		t.Errorf("primaryPort = %v", st["primaryPort"])
	}
	if st["portMappingEnabled"] != true {
		t.Errorf("portMappingEnabled = %v", st["portMappingEnabled"])
	}
	if st["allowManaged"] != true || st["allowGlobal"] != true || st["allowDefault"] != false || st["allowDNS"] != false {
		t.Errorf("unexpected allow flags: %v", st)
	}
	for _, key := range []string{"primary_port", "allow_managed", "allowGlobal"} {
		if _, bad := st[key]; bad && key != "allowGlobal" {
			t.Errorf("snake_case key %q leaked into local.conf", key)
		}
	}
}

func TestWriteLocalConfOnlyWritesOnChange(t *testing.T) {
	dir := t.TempDir()
	s := DefaultSettings()
	changed, err := WriteLocalConf(dir, s)
	if err != nil || !changed {
		t.Fatalf("first write: changed=%v err=%v", changed, err)
	}
	changed, err = WriteLocalConf(dir, s)
	if err != nil || changed {
		t.Fatalf("second identical write: changed=%v err=%v", changed, err)
	}
	s.AllowDefault = true
	changed, err = WriteLocalConf(dir, s)
	if err != nil || !changed {
		t.Fatalf("changed write: changed=%v err=%v", changed, err)
	}
}

func TestSaveLoadSettings(t *testing.T) {
	dir := t.TempDir()
	s := DefaultSettings()
	s.Networks = []string{"8056c2e21c000001"}
	s.AllowDNS = true
	if err := SaveSettings(dir, s); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadSettings(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got.Networks) != 1 || got.Networks[0] != "8056c2e21c000001" || !got.AllowDNS || !got.PolicyRouting {
		t.Fatalf("unexpected loaded settings: %+v", got)
	}
	raw, _ := os.ReadFile(SettingsPath(dir))
	if !strings.Contains(string(raw), `"networks"`) {
		t.Fatalf("settings.json missing networks: %s", raw)
	}
}

func TestLoadSettingsMissingFileReturnsDefaults(t *testing.T) {
	got, err := LoadSettings(t.TempDir())
	if err != nil {
		t.Fatalf("load missing: %v", err)
	}
	def := DefaultSettings()
	if got.PrimaryPort != def.PrimaryPort || !got.AllowManaged || !got.PolicyRouting || len(got.Networks) != 0 {
		t.Fatalf("unexpected defaults: %+v", got)
	}
}

func TestLanCIDR(t *testing.T) {
	cases := map[string]string{
		"192.168.5.1": "192.168.5.0/24",
		"172.16.10.1": "172.16.10.0/24",
		"fd00::1":     "",
		"not-an-ip":   "",
		"":            "",
	}
	for in, want := range cases {
		if got := lanCIDR(in); got != want {
			t.Errorf("lanCIDR(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMergeEnvReplacesWithoutDuplicates(t *testing.T) {
	got := mergeEnv([]string{"A=1", "B=2", "PATH=/bin"}, map[string]string{"B": "9", "C": "3"})
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "B=2") {
		t.Fatalf("old value kept: %v", got)
	}
	for _, want := range []string{"A=1", "B=9", "C=3", "PATH=/bin"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %v", want, got)
		}
	}
}
