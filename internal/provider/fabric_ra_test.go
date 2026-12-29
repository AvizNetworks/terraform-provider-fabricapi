package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ONES corrupts topologies generated concurrently, so CreateFabricData must
// never have two addFabricData requests in flight.
func TestCreateFabricDataSerialized(t *testing.T) {
	var inFlight, maxInFlight int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&inFlight, 1)
		for {
			m := atomic.LoadInt32(&maxInFlight)
			if n <= m || atomic.CompareAndSwapInt32(&maxInFlight, m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := &APIClient{ConfigEndpoint: srv.URL, Token: "t"}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := c.CreateFabricData(context.Background(), FabricDataRequest{Name: fmt.Sprint(i)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if maxInFlight != 1 {
		t.Fatalf("max concurrent addFabricData requests = %d, want 1", maxInFlight)
	}
}

// Tests for the GB200 / H100 / Vera Rubin / Aviz RA 1.0 node types and the
// NICo, NVCM and Gateway options (GFX-6678), mirroring ONES-APPS GFX-5989.

// raInput is a valid E-W-only fabric of the given type and node type. Rack
// node types get one full-width SU of 1 node per rack.
func raInput(fabricType, nodeType string) fabricInput {
	in := fabricInput{
		Type:          fabricType,
		NodeType:      nodeType,
		NumOfSUs:      1,
		MaxNumOfSUs:   1,
		TenantControl: tenantControlOnes,
		EnableEW:      true,
	}
	if isRackNodeType(nodeType) {
		in.RackHostMap = map[string]map[string]string{"0": rackMap(in.racksPerSu(), "1")}
	} else {
		in.FlatHostMap = map[string]string{"0": "2"}
	}
	// SpX RA fills in 172; Aviz RA GB200 defaults to InfiniBand (no subnet).
	if !isSpxRa(fabricType) && !(fabricType == fabricTypeAviz && nodeType == "gb200") {
		in.StartingSubnetGpu = "192"
	}
	return in
}

func rackMap(n int, count string) map[string]string {
	m := map[string]string{}
	for r := 1; r <= n; r++ {
		m[fmt.Sprintf("rack%d", r)] = count
	}
	return m
}

// withNS turns on N-S with a shared user/storage subnet.
func withNS(in fabricInput) fabricInput {
	in.EnableNS = true
	in.NsOperatingSystem = "cumulus"
	in.StartingSubnetCpu = "10.2"
	return in
}

func checkIssues(t *testing.T, in fabricInput, wantIssue string) {
	t.Helper()
	in.applyForcedDefaults()
	issues := in.validate()
	if wantIssue == "" {
		if len(issues) != 0 {
			t.Fatalf("expected no issues, got %+v", issues)
		}
		return
	}
	if !hasIssue(issues, wantIssue) {
		t.Fatalf("expected issue %q, got %+v", wantIssue, issues)
	}
}

func TestFabricNodeTypesPerFabricType(t *testing.T) {
	cases := []struct {
		fabricType, nodeType, wantIssue string
	}{
		// The 12-fabric create matrix (plus the legacy SpX RA 2.1 string).
		{fabricTypeSpX, "hgx_32", ""},
		{fabricTypeSpX, "hgx_64", ""},
		{fabricTypeAviz, "hgx_32", ""},
		{fabricTypeAviz, "hgx_64", ""},
		{fabricTypeSpX, "gb200", ""},
		{fabricTypeAviz, "gb200", ""},
		{fabricTypeAviz, nodeTypeVeraRubin, ""},
		{fabricTypeSpX, "gb300", ""},
		{fabricTypeSpX21, "b300_32", ""},
		{fabricTypeSpX21, "hgx_32", ""},
		{fabricTypeSpX, "rtxpro_4", ""},
		{fabricTypeAviz, "rtxpro_8", ""},
		// Legacy default kept for existing Aviz RA configs.
		{fabricTypeAviz, "dgx", ""},
		// Not offered.
		{fabricTypeSpX, nodeTypeVeraRubin, "Unsupported node type"},
		{fabricTypeSpX21, nodeTypeVeraRubin, "Unsupported node type"},
		{fabricTypeSpX, "dgx", "Unsupported node type"},
		{fabricTypeAviz, "gb100", "Unsupported node type"},
		// Size not chosen.
		{fabricTypeSpX, "hgx", "Size per SU is required"},
		{fabricTypeAviz, "b300", "Size per SU is required"},
		{fabricTypeAviz, "rtxpro", "Size per SU is required"},
	}
	for _, tc := range cases {
		t.Run(tc.fabricType+"/"+tc.nodeType, func(t *testing.T) {
			checkIssues(t, raInput(tc.fabricType, tc.nodeType), tc.wantIssue)
		})
	}
}

func TestFabricH100SizePerSu(t *testing.T) {
	if got := suSizeFor("hgx_32"); got != 32 {
		t.Fatalf("suSizeFor(hgx_32) = %d, want 32", got)
	}
	if got := suSizeFor("hgx_64"); got != 64 {
		t.Fatalf("suSizeFor(hgx_64) = %d, want 64", got)
	}
	if got := suSizeFor("dgx"); got != 0 {
		t.Fatalf("suSizeFor(dgx) = %d, want 0 (not sent)", got)
	}

	// hgx_64: 64 hosts per SU, max 16 SUs.
	in := raInput(fabricTypeAviz, "hgx_64")
	in.FlatHostMap = map[string]string{"0": "64"}
	checkIssues(t, in, "")
	in.FlatHostMap = map[string]string{"0": "65"}
	checkIssues(t, in, "Value must be between 1 and 64")
	in = raInput(fabricTypeAviz, "hgx_64")
	in.NumOfSUs, in.MaxNumOfSUs = 17, 17
	checkIssues(t, in, "Value must be between 1 and 16")

	// hgx_32: 32 hosts per SU.
	in = raInput(fabricTypeSpX, "hgx_32")
	in.FlatHostMap = map[string]string{"0": "33"}
	checkIssues(t, in, "Value must be between 1 and 32")
}

func TestFabricVeraRubin(t *testing.T) {
	in := raInput(fabricTypeAviz, nodeTypeVeraRubin)
	if n := in.racksPerSu(); n != 14 {
		t.Fatalf("racksPerSu = %d, want 14", n)
	}
	checkIssues(t, in, "")

	// 128 SUs allowed, 129 not.
	in.NumOfSUs, in.MaxNumOfSUs = 128, 128
	in.RackHostMap = map[string]map[string]string{}
	for su := 0; su < 128; su++ {
		in.RackHostMap[fmt.Sprint(su)] = rackMap(14, "18")
	}
	checkIssues(t, in, "")
	in.NumOfSUs, in.MaxNumOfSUs = 129, 129
	checkIssues(t, in, "Value must be between 1 and 128")

	// Ethernet only.
	in = raInput(fabricTypeAviz, nodeTypeVeraRubin)
	in.NetworkType, in.NetworkTypeSet, in.StartingSubnetGpu = networkTypeInfiniband, true, ""
	checkIssues(t, in, "Unsupported network type")

	// Missing rack, too many nodes, flat host map, no dedicated storage.
	in = raInput(fabricTypeAviz, nodeTypeVeraRubin)
	delete(in.RackHostMap["0"], "rack14")
	checkIssues(t, in, "Racks/Nodes must be specified for every rack")
	in = raInput(fabricTypeAviz, nodeTypeVeraRubin)
	in.RackHostMap["0"]["rack3"] = "19"
	checkIssues(t, in, "Value must be between 1 and 18")
	in = raInput(fabricTypeAviz, nodeTypeVeraRubin)
	in.RackHostMap, in.FlatHostMap = nil, map[string]string{"0": "2"}
	checkIssues(t, in, "Racks/Nodes per SU are required")
	in = withNS(raInput(fabricTypeAviz, nodeTypeVeraRubin))
	in.DedicatedStorage, in.StartingSubnetStorage = true, "10.3"
	checkIssues(t, in, "Dedicated Storage Network is not supported for GB200/GB300/Vera Rubin")
}

func TestFabricGB300RacksPerSu(t *testing.T) {
	// SpX RA: 2 or 3, read from SU 0.
	in := raInput(fabricTypeSpX, "gb300")
	in.RackHostMap = map[string]map[string]string{"0": rackMap(2, "18")}
	if n := in.racksPerSu(); n != 2 {
		t.Fatalf("SpX gb300 with 2 racks: racksPerSu = %d, want 2", n)
	}
	checkIssues(t, in, "")
	in.RackHostMap = map[string]map[string]string{"0": rackMap(3, "18")}
	checkIssues(t, in, "")
	// Every SU follows SU 0.
	in.NumOfSUs, in.MaxNumOfSUs = 2, 2
	in.RackHostMap = map[string]map[string]string{"0": rackMap(2, "1"), "1": rackMap(3, "1")}
	checkIssues(t, in, "GB300 has 2 racks per SU")

	// Aviz RA stays at 3.
	in = raInput(fabricTypeAviz, "gb300")
	in.RackHostMap = map[string]map[string]string{"0": rackMap(2, "1")}
	checkIssues(t, in, "Racks/Nodes must be specified for every rack")
}

func TestFabricGB200NetworkType(t *testing.T) {
	// Defaults: InfiniBand on Aviz RA (unchanged), Ethernet on SpX RA.
	in := raInput(fabricTypeAviz, "gb200")
	in.StartingSubnetGpu = ""
	in.applyForcedDefaults()
	if in.NetworkType != networkTypeInfiniband {
		t.Fatalf("Aviz RA gb200 default network type = %q, want infiniband", in.NetworkType)
	}
	in = raInput(fabricTypeSpX, "gb200")
	in.applyForcedDefaults()
	if in.NetworkType != networkTypeEthernet || in.StartingSubnetGpu != spxGpuSubnet {
		t.Fatalf("SpX RA gb200 default = %q / gpu %q, want ethernet / 172", in.NetworkType, in.StartingSubnetGpu)
	}

	// Both technologies are now accepted for GB200 on both fabric types.
	for _, ft := range []string{fabricTypeAviz, fabricTypeSpX} {
		eth := raInput(ft, "gb200")
		eth.NetworkType, eth.NetworkTypeSet = networkTypeEthernet, true
		if !isSpxRa(ft) {
			eth.StartingSubnetGpu = "192"
		}
		checkIssues(t, eth, "")
		ib := raInput(ft, "gb200")
		ib.NetworkType, ib.NetworkTypeSet, ib.StartingSubnetGpu = networkTypeInfiniband, true, ""
		checkIssues(t, ib, "")
	}

	// SpX RA InfiniBand sends no GPU subnet.
	ib := raInput(fabricTypeSpX, "hgx_32")
	ib.NetworkType, ib.NetworkTypeSet = networkTypeInfiniband, true
	ib.applyForcedDefaults()
	if ib.StartingSubnetGpu != "" {
		t.Fatalf("SpX RA InfiniBand got GPU subnet %q, want none", ib.StartingSubnetGpu)
	}
}

func TestFabricGpuScaleMode(t *testing.T) {
	cases := []struct {
		nodeType, networkType string
		enableEW              bool
		wantMode              string
		wantScaleUp           bool
	}{
		{"hgx_32", networkTypeEthernet, true, "SCALE_OUT_ETH", false},
		{"hgx_64", networkTypeInfiniband, true, "SCALE_OUT_IB", false},
		{"gb200", networkTypeEthernet, true, "SCALE_OUT_SCALE_UP_ETH", true},
		{"gb200", networkTypeInfiniband, true, "SCALE_OUT_SCALE_UP_IB", true},
		{"gb300", networkTypeEthernet, true, "SCALE_OUT_SCALE_UP_ETH", true},
		{nodeTypeVeraRubin, networkTypeEthernet, true, "SCALE_OUT_SCALE_UP_ETH", true},
		{"hgx_32", networkTypeEthernet, false, "SCALE_NONE", false},
		{nodeTypeVeraRubin, networkTypeEthernet, false, "SCALE_NONE", true},
	}
	for _, tc := range cases {
		mode, scaleUp := gpuScaleModeFor(tc.nodeType, tc.networkType, tc.enableEW)
		if mode != tc.wantMode || scaleUp != tc.wantScaleUp {
			t.Errorf("%s/%s/EW=%t: got %s/%t, want %s/%t", tc.nodeType, tc.networkType, tc.enableEW, mode, scaleUp, tc.wantMode, tc.wantScaleUp)
		}
	}
}

func TestFabricNico(t *testing.T) {
	// NICo turns on DPU HBN, VXLAN and BGP unnumbered.
	in := withNS(raInput(fabricTypeSpX, "hgx_32"))
	in.NicoEnabled, in.NicoEnabledSet = true, true
	in.applyForcedDefaults()
	if !in.DpuHbn || !in.IsVxlanFabric || in.NsBgpMode != nsBgpModeUnnumbered {
		t.Fatalf("NICo defaults: dpuHbn=%t vxlan=%t bgp=%q, want true/true/unnumbered", in.DpuHbn, in.IsVxlanFabric, in.NsBgpMode)
	}
	if issues := in.validate(); len(issues) != 0 {
		t.Fatalf("expected no issues, got %+v", issues)
	}

	cases := []struct {
		name      string
		mutate    func(*fabricInput)
		wantIssue string
	}{
		{"Aviz RA", func(in *fabricInput) { *in = withNS(raInput(fabricTypeAviz, "hgx_32")) }, "NICo is only available for NVIDIA SpX RA"},
		{"no N-S", func(in *fabricInput) { *in = raInput(fabricTypeSpX, "hgx_32") }, "NICo requires N-S networking"},
		{"DPU HBN off", func(in *fabricInput) { in.DpuHbn, in.DpuHbnSet = false, true }, "NICo requires DPU HBN"},
		{"numbered", func(in *fabricInput) { in.NsBgpMode = nsBgpModeNumbered }, "NICo requires BGP unnumbered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := withNS(raInput(fabricTypeSpX, "hgx_32"))
			tc.mutate(&in)
			in.NicoEnabled, in.NicoEnabledSet = true, true
			checkIssues(t, in, tc.wantIssue)
		})
	}
}

func TestFabricNvcm(t *testing.T) {
	ok := raInput(fabricTypeSpX, "hgx_32")
	ok.EwConfigManager = ewConfigManagerNvcm
	checkIssues(t, ok, "")

	// With N-S on, NVCM ticks NICo (and so DPU HBN), unless NICo is set.
	in := withNS(ok)
	in.applyForcedDefaults()
	if !in.NicoEnabled || !in.DpuHbn {
		t.Fatalf("NVCM with N-S: nico=%t dpuHbn=%t, want both true", in.NicoEnabled, in.DpuHbn)
	}
	in = withNS(ok)
	in.NicoEnabled, in.NicoEnabledSet = false, true
	in.applyForcedDefaults()
	if in.NicoEnabled {
		t.Fatal("NVCM overrode an explicit nico_enabled = false")
	}
	checkIssues(t, in, "")

	for name, in := range map[string]fabricInput{
		"Aviz RA": raInput(fabricTypeAviz, "hgx_32"),
		"GB200":   raInput(fabricTypeSpX, "gb200"),
		"InfiniBand": func() fabricInput {
			i := raInput(fabricTypeSpX, "hgx_32")
			i.NetworkType, i.NetworkTypeSet = networkTypeInfiniband, true
			return i
		}(),
		"no E-W": func() fabricInput { i := raInput(fabricTypeSpX, "hgx_32"); i.EnableEW = false; return i }(),
	} {
		t.Run(name, func(t *testing.T) {
			in.EwConfigManager = ewConfigManagerNvcm
			checkIssues(t, in, "NVCM is not available for this fabric")
		})
	}
}

func TestFabricGateway(t *testing.T) {
	in := withNS(raInput(fabricTypeAviz, "hgx_32"))
	in.Gateway = true
	checkIssues(t, in, "")

	in = raInput(fabricTypeAviz, "hgx_32")
	in.Gateway = true
	checkIssues(t, in, "Aviz Gateway requires N-S networking")
}

// The new request fields are omitted when unused, so existing configurations
// send byte-for-byte what they did before.
func TestFabricDataRequestNewFieldsOmitEmpty(t *testing.T) {
	b, err := json.Marshal(FabricDataRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"isDPUFabric", "nicoEnabled", "ewConfigManager", `"gateway"`, "isGatewayFabric", "borderLeafGatewayMode", "gatewayWriterMode", "suSize"} {
		if strings.Contains(string(b), field) {
			t.Errorf("%s should be omitted when unset: %s", field, b)
		}
	}
}

func TestFabricDpuHbnDefaultsUnnumbered(t *testing.T) {
	// DPU HBN alone with N-S defaults to unnumbered, like the UI.
	in := withNS(raInput(fabricTypeAviz, "hgx_32"))
	in.DpuHbn, in.DpuHbnSet = true, true
	in.applyForcedDefaults()
	if in.NsBgpMode != nsBgpModeUnnumbered {
		t.Fatalf("dpu_hbn + N-S: bgp=%q, want unnumbered", in.NsBgpMode)
	}
	// An explicit "numbered" is kept and allowed.
	in = withNS(raInput(fabricTypeAviz, "hgx_32"))
	in.DpuHbn, in.DpuHbnSet, in.NsBgpMode = true, true, nsBgpModeNumbered
	in.applyForcedDefaults()
	if in.NsBgpMode != nsBgpModeNumbered {
		t.Fatalf("explicit numbered overwritten: %q", in.NsBgpMode)
	}
	if issues := in.validate(); len(issues) != 0 {
		t.Fatalf("expected no issues, got %+v", issues)
	}
	// Without N-S nothing changes.
	in = raInput(fabricTypeAviz, "hgx_32")
	in.DpuHbn, in.DpuHbnSet = true, true
	in.applyForcedDefaults()
	if in.NsBgpMode != "" {
		t.Fatalf("dpu_hbn without N-S: bgp=%q, want empty", in.NsBgpMode)
	}
}
