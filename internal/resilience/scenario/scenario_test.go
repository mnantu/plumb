package scenario

import (
	"errors"
	"reflect"
	"testing"

	"github.com/mnantu/plumb/internal/config"
	"github.com/mnantu/plumb/internal/topology"
)

// testTopo is a 3-zone cluster: primary db-1 in a, standbys db-2 (b) and
// db-3 (c), three etcd voters (one per zone), and one pgbouncer router with
// two instances spread over zones a and b.
func testTopo(placement topology.PrimaryPlacement) topology.Topology {
	return topology.Topology{
		Name:             "orders-db",
		PrimaryPlacement: placement,
		Nodes: []topology.Node{
			{Name: "db-1", Zone: "a", Role: topology.RolePrimary},
			{Name: "db-2", Zone: "b", Role: topology.RoleStandby},
			{Name: "db-3", Zone: "c", Role: topology.RoleStandby},
		},
		Consensus: []topology.ConsensusMember{
			{Name: "etcd-1", Zone: "a"},
			{Name: "etcd-2", Zone: "b"},
			{Name: "etcd-3", Zone: "c"},
		},
		Routers: []topology.Router{
			{Name: "pgb-a", Kind: "pgbouncer", Instances: map[string]int{"a": 1, "b": 2}},
		},
	}
}

func sc(name string, sels ...config.Selector) config.Scenario {
	return config.Scenario{Name: name, Lose: config.Lose{Selectors: sels}}
}

func policy(scenarios ...config.Scenario) *config.Policy {
	return &config.Policy{
		Scenarios: scenarios,
		Cluster:   config.Cluster{PrimaryPlacement: "any"},
		Limits:    config.Limits{MaxCases: 500},
	}
}

func TestExpandDeterministic(t *testing.T) {
	p := policy(
		sc("zone-any", config.Selector{Zone: "any"}),
		sc("zone-node", config.Selector{Zone: "any"}, config.Selector{Node: "any"}),
		sc("etcd", config.Selector{Component: "etcd", Count: 2}),
		sc("compound", config.Selector{Zone: "b"}, config.Selector{Component: "pgbouncer", Count: 1}),
	)
	tt := testTopo(topology.PrimaryAny)

	a, err := Expand(p, tt)
	if err != nil {
		t.Fatalf("first expansion: %v", err)
	}
	b, err := Expand(p, tt)
	if err != nil {
		t.Fatalf("second expansion: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("expansion is not deterministic:\nfirst:  %v\nsecond: %v", a, b)
	}
}

func TestExpandComplete(t *testing.T) {
	tt := testTopo(topology.PrimaryAny)
	comps := Instances(tt, nil)
	zones := tt.Zones()
	nodes := tt.NodeNames()
	sbs := tt.Standbys()

	tests := []struct {
		name string
		sc   config.Scenario
		want int
	}{
		{"zone any", sc("s", config.Selector{Zone: "any"}), len(zones)},
		{"zone named", sc("s", config.Selector{Zone: "a"}), 1},
		{"node any", sc("s", config.Selector{Node: "any"}), len(nodes)},
		{"node replica", sc("s", config.Selector{Node: "replica"}), len(sbs)},
		{"node primary", sc("s", config.Selector{Node: "primary"}), 1},
		{"etcd one", sc("s", config.Selector{Component: "etcd", Count: 1}), 3},
		{"etcd two", sc("s", config.Selector{Component: "etcd", Count: 2}), 3}, // C(3,2)
		{"zone any x etcd one", sc("s", config.Selector{Zone: "any"}, config.Selector{Component: "etcd", Count: 1}), 9},
		{"pgbouncer one", sc("s", config.Selector{Component: "pgbouncer", Count: 1}), 3}, // a, b#0, b#1
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Cases(tc.sc, tt, comps)
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d cases (%v), want %d", len(got), labels(got), tc.want)
			}
		})
	}
}

func TestExpandIdempotent(t *testing.T) {
	tt := testTopo(topology.PrimaryAny)
	comps := Instances(tt, nil)

	// Losing a zone and then naming one of its nodes again must not add a
	// case or change the loss set: the union is a fixed point.
	base, err := Cases(sc("s", config.Selector{Zone: "a"}), tt, comps)
	if err != nil {
		t.Fatalf("expand base: %v", err)
	}
	redundant, err := Cases(sc("s", config.Selector{Zone: "a"}, config.Selector{Node: "db-1"}), tt, comps)
	if err != nil {
		t.Fatalf("expand redundant: %v", err)
	}
	doubled, err := Cases(sc("s", config.Selector{Zone: "a"}, config.Selector{Zone: "a"}), tt, comps)
	if err != nil {
		t.Fatalf("expand doubled: %v", err)
	}
	if len(base) != 1 || len(redundant) != 1 || len(doubled) != 1 {
		t.Fatalf("expected one case each, got base=%d redundant=%d doubled=%d", len(base), len(redundant), len(doubled))
	}
	if base[0].key() != redundant[0].key() || base[0].key() != doubled[0].key() {
		t.Fatalf("loss sets diverged:\nbase:      %v\nredundant: %v\ndoubled:   %v", base[0], redundant[0], doubled[0])
	}
	if redundant[0].Label != "a" {
		t.Fatalf("node subsumed by its zone should not appear in the label, got %q", redundant[0].Label)
	}

	// A cross product of named values stays a single resolved case.
	mixed, err := Cases(sc("s", config.Selector{Zone: "b"}, config.Selector{Node: "db-2"}, config.Selector{Node: "db-3"}), tt, comps)
	if err != nil {
		t.Fatalf("expand mixed: %v", err)
	}
	if len(mixed) != 1 {
		t.Fatalf("expected one case, got %d: %v", len(mixed), labels(mixed))
	}
	if !mixed[0].NodeLost("db-2") || !mixed[0].NodeLost("db-3") || !mixed[0].ZoneLost("b") {
		t.Fatalf("mixed case lost the wrong set: %+v", mixed[0])
	}
}

func TestExpandPrimaryPlacement(t *testing.T) {
	comps := Instances(testTopo(topology.PrimaryAny), nil)

	ttAny := testTopo(topology.PrimaryAny)
	ttCur := testTopo(topology.PrimaryCurrent)

	tests := []struct {
		name string
		sc   config.Scenario
		any  bool
		cur  bool
	}{
		{"zone with primary", sc("s", config.Selector{Zone: "a"}), true, true},
		{"zone without primary", sc("s", config.Selector{Zone: "b"}), true, false},
		{"node primary", sc("s", config.Selector{Node: "primary"}), true, true},
		{"node standby", sc("s", config.Selector{Node: "db-3"}), false, false},
		{"etcd voter", sc("s", config.Selector{Component: "etcd", Count: 1}), false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			anyCases, err := Cases(tc.sc, ttAny, comps)
			if err != nil {
				t.Fatalf("expand (any): %v", err)
			}
			curCases, err := Cases(tc.sc, ttCur, comps)
			if err != nil {
				t.Fatalf("expand (current): %v", err)
			}
			for _, c := range anyCases {
				if c.PrimaryLost != tc.any {
					t.Errorf("placement any: case %q primary lost = %v, want %v", c.Label, c.PrimaryLost, tc.any)
				}
			}
			for _, c := range curCases {
				if c.PrimaryLost != tc.cur {
					t.Errorf("placement current: case %q primary lost = %v, want %v", c.Label, c.PrimaryLost, tc.cur)
				}
			}
		})
	}
}

func TestExpandZoneCaseLosesZoneNodes(t *testing.T) {
	tt := testTopo(topology.PrimaryAny)
	comps := Instances(tt, nil)

	cases, err := Cases(sc("s", config.Selector{Zone: "a"}), tt, comps)
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if len(cases) != 1 {
		t.Fatalf("expected one case, got %d", len(cases))
	}
	c := cases[0]
	if !c.NodeLost("db-1") {
		t.Fatalf("zone case must lose the zone's nodes: %+v", c)
	}
	if c.NodeLost("db-2") || c.NodeLost("db-3") {
		t.Fatalf("zone case must not lose nodes in other zones: %+v", c)
	}
	if c.Label != "a" {
		t.Fatalf("label = %q, want %q", c.Label, "a")
	}
}

func TestExpandComponentCombinations(t *testing.T) {
	tt := testTopo(topology.PrimaryAny)
	comps := Instances(tt, nil)

	cases, err := Cases(sc("s", config.Selector{Component: "etcd", Count: 2}), tt, comps)
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	want := []string{
		"etcd/etcd-1+etcd/etcd-2",
		"etcd/etcd-1+etcd/etcd-3",
		"etcd/etcd-2+etcd/etcd-3",
	}
	if !reflect.DeepEqual(labels(cases), want) {
		t.Fatalf("got %v, want %v", labels(cases), want)
	}
}

func TestExpandErrors(t *testing.T) {
	tt := testTopo(topology.PrimaryAny)
	comps := Instances(tt, nil)

	tests := []struct {
		name     string
		sc       config.Scenario
		contains string
	}{
		{"unknown zone", sc("s", config.Selector{Zone: "nope"}), "zone \"nope\" is not declared"},
		{"unknown node", sc("s", config.Selector{Node: "nope"}), "node \"nope\" is not declared"},
		{"unknown component", sc("s", config.Selector{Component: "nope"}), "has no declared instances"},
		{"count over instances", sc("s", config.Selector{Component: "etcd", Count: 4}), "declares 3 instances"},
		{"empty selectors", config.Scenario{Name: "s"}, "no loss selectors"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Cases(tc.sc, tt, comps)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strContains(err.Error(), tc.contains) {
				t.Fatalf("error %q does not contain %q", err, tc.contains)
			}
		})
	}

	// No standbys: "replica" cannot expand.
	onlyPrimary := topology.Topology{
		Name:             "solo",
		PrimaryPlacement: topology.PrimaryAny,
		Nodes:            []topology.Node{{Name: "db-1", Zone: "a", Role: topology.RolePrimary}},
	}
	if _, err := Cases(sc("s", config.Selector{Node: "replica"}), onlyPrimary, nil); err == nil {
		t.Fatal("expected an error for replica with no standbys")
	}
}

func TestExpandCap(t *testing.T) {
	tt := testTopo(topology.PrimaryAny)

	p := policy(sc("zone-any", config.Selector{Zone: "any"}), sc("zone-node", config.Selector{Zone: "any"}, config.Selector{Node: "any"}))
	// 3 zone cases + 9 zone×node cases = 12 total.
	p.Limits.MaxCases = 12
	if _, err := Expand(p, tt); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	p.Limits.MaxCases = 4
	_, err := Expand(p, tt)
	if err == nil {
		t.Fatal("expected a cap error")
	}
	var capErr *CapExceeded
	if !errors.As(err, &capErr) {
		t.Fatalf("expected *CapExceeded, got %T: %v", err, err)
	}
	if !strContains(err.Error(), "limits.max_cases=4") {
		t.Fatalf("error %q does not name the cap", err)
	}
}

func labels(cases []Case) []string {
	out := make([]string, 0, len(cases))
	for _, c := range cases {
		out = append(out, c.Label)
	}
	return out
}

func strContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
