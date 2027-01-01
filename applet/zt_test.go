package applet

import "testing"

func TestParseZTInfo(t *testing.T) {
	raw := []byte(`{"address":"a1b2c3d4e5","version":"1.4.6","online":true,"tcpFallbackActive":false}`)
	info, err := parseZTInfo(raw)
	if err != nil {
		t.Fatalf("parse info: %v", err)
	}
	if info.Address != "a1b2c3d4e5" || info.Version != "1.4.6" || !info.Online {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestParseZTInfoPlanetFields(t *testing.T) {
	raw := []byte(`{"address":"a1b2c3d4e5","version":"1.4.6","online":true,"tcpFallbackActive":false,"planetWorldId":149604618,"planetWorldTimestamp":1567191349589}`)
	info, err := parseZTInfo(raw)
	if err != nil {
		t.Fatalf("parse info: %v", err)
	}
	if info.PlanetWorldID != earthWorldID || info.PlanetWorldTimestamp != 1567191349589 {
		t.Fatalf("unexpected planet fields: %+v", info)
	}
}

func TestParseZTNetworks(t *testing.T) {
	raw := []byte(`[{"id":"8056c2e21c000001","nwid":"8056c2e21c000001","name":"home","status":"OK","type":"PRIVATE","mac":"aa:bb:cc:dd:ee:ff","assignedAddresses":["10.147.17.5/24"],"routes":[{"target":"10.147.17.0/24","via":null}],"portDeviceName":"ztks5a2b3c","allowManaged":true,"allowGlobal":false,"allowDefault":false,"allowDNS":false}]`)
	nets, err := parseZTNetworks(raw)
	if err != nil {
		t.Fatalf("parse networks: %v", err)
	}
	if len(nets) != 1 {
		t.Fatalf("want 1 network, got %d", len(nets))
	}
	n := nets[0]
	if n.ID != "8056c2e21c000001" || n.Status != "OK" || n.PortDeviceName != "ztks5a2b3c" {
		t.Fatalf("unexpected network: %+v", n)
	}
	if len(n.AssignedAddresses) != 1 || n.AssignedAddresses[0] != "10.147.17.5/24" {
		t.Fatalf("unexpected addresses: %v", n.AssignedAddresses)
	}
	if !n.AllowManaged || n.AllowGlobal || n.AllowDefault || n.AllowDNS {
		t.Fatalf("unexpected flags: %+v", n)
	}
}

func TestParseZTNetworksEmpty(t *testing.T) {
	for _, raw := range []string{"", "  \n", "null", "not-json"} {
		nets, err := parseZTNetworks([]byte(raw))
		if err != nil {
			t.Errorf("parse %q returned error: %v", raw, err)
		}
		if len(nets) != 0 {
			t.Errorf("parse %q returned %d networks", raw, len(nets))
		}
	}
}
