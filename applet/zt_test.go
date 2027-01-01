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

func TestParseZTPeers(t *testing.T) {
	raw := []byte(`[
		{"address":"d1e2f3a4b5","lastSend":1,"lastReceive":2,"paths":[{"address":"1.2.3.4/9993","lastSend":1,"lastReceive":2,"active":true,"preferred":true,"trustedPathId":0}],"latency":12,"version":"1.4.6","role":"LEAF"},
		{"address":"a1a2a3a4a5","lastSend":0,"lastReceive":0,"paths":[],"latency":-1,"version":"","role":"PLANET"},
		{"address":"a1b2c3d4e5","lastSend":1,"lastReceive":2,"paths":[{"address":"5.6.7.8/9993","lastSend":1,"lastReceive":2,"active":false,"preferred":false}],"latency":30,"version":"1.4.6","role":"leaf"},
		{"address":"b1b2c3d4e5","lastSend":1,"lastReceive":2,"paths":[{"address":"9.9.9.9/9993","lastSend":1,"lastReceive":2,"active":true,"preferred":true}],"latency":5,"version":"1.4.6","role":"LEAF"}
	]`)
	peers, err := parseZTPeers(raw)
	if err != nil {
		t.Fatalf("parse peers: %v", err)
	}
	want := []string{"a1a2a3a4a5", "b1b2c3d4e5", "d1e2f3a4b5", "a1b2c3d4e5"}
	if len(peers) != len(want) {
		t.Fatalf("want %d peers, got %d: %+v", len(want), len(peers), peers)
	}
	for i, addr := range want {
		if peers[i].Address != addr {
			t.Fatalf("peer[%d] = %s, want %s (order: %+v)", i, peers[i].Address, addr, peers)
		}
	}
	if peers[0].Role != "PLANET" || peers[3].Role != "LEAF" {
		t.Fatalf("roles not upper-cased: %+v", peers)
	}
	if peers[0].Paths == nil || len(peers[0].Paths) != 0 {
		t.Fatalf("empty paths should decode to empty slice: %+v", peers[0])
	}
	if peers[1].Latency != 5 || len(peers[1].Paths) != 1 || !peers[1].Paths[0].Preferred {
		t.Fatalf("unexpected leaf peer: %+v", peers[1])
	}
}

func TestParseZTPeersEmpty(t *testing.T) {
	for _, raw := range []string{"", "  \n", "null", "not-json"} {
		peers, err := parseZTPeers([]byte(raw))
		if err != nil {
			t.Errorf("parse %q returned error: %v", raw, err)
		}
		if len(peers) != 0 {
			t.Errorf("parse %q returned %d peers", raw, len(peers))
		}
	}
}

func TestBuildZTPeerViews(t *testing.T) {
	now := int64(1_700_000_000_000)
	maj, min, rev := 1, 4, 6
	neg := -1
	peers := []ZTPeer{
		{Address: "a1b2c3d4e5", Role: "LEAF", VersionMajor: &maj, VersionMinor: &min, VersionRev: &rev, Latency: 12,
			Paths: []ZTPeerPath{{Address: "1.2.3.4/9993", Active: true, Preferred: true, LastSend: uint64(now - 1500), LastReceive: uint64(now - 2500)}}},
		{Address: "b1b2c3d4e5", Role: "LEAF", VersionMajor: &neg, Version: "1.4.6", Latency: -1,
			Paths: []ZTPeerPath{{Address: "5.6.7.8/9993", Active: false, Preferred: false}}},
		{Address: "c1b2c3d4e5", Role: "PLANET"},
	}
	views := BuildZTPeerViews(peers, now)
	if len(views) != 3 {
		t.Fatalf("want 3 views, got %d", len(views))
	}
	v := views[0]
	if v.Address != "a1b2c3d4e5" || v.Version != "1.4.6" || v.Role != "LEAF" || v.Latency != 12 ||
		v.Link != "DIRECT" || v.LastTX != 1500 || v.LastRX != 2500 || v.Path != "1.2.3.4/9993" {
		t.Fatalf("unexpected direct view: %+v", v)
	}
	// versionMajor < 0: CLI prints "-", we fall back to the plain version string.
	if v := views[1]; v.Version != "1.4.6" || v.Link != "RELAY" || v.LastTX != -1 || v.LastRX != -1 || v.Path != "-" {
		t.Fatalf("unexpected relay view: %+v", v)
	}
	// No version info at all and no preferred path.
	if v := views[2]; v.Version != "-" || v.Role != "PLANET" || v.Link != "RELAY" || v.LastTX != -1 || v.Path != "-" {
		t.Fatalf("unexpected bare view: %+v", v)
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
