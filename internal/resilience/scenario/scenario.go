// Package scenario expands a policy's loss selectors into concrete failure
// cases against a topology.
//
// Expansion (PLAN §8):
//
//   - zone: any | <name> — one or all declared zones
//   - node: primary | replica | any | <name> — one or all declared nodes
//   - component: <kind> — instances of a declared component kind, in the
//     selector's count
//
// A scenario's selectors are crossed (cross product), cases that resolve to
// the same loss set collapse to one, and the result is returned in a stable
// order so reports are reproducible. The total number of cases is bounded by
// limits.max_cases; exceeding the cap is a hard error, never a silent
// truncation.
//
// primary_placement (PLAN §8) controls whether a zone-loss case counts as
// losing the primary: with "any" (the default) every zone-loss case is
// evaluated as if the primary sat in the lost zone; with "current" the
// primary is evaluated at its declared node.
package scenario

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mnantu/plumb/internal/config"
	"github.com/mnantu/plumb/internal/topology"
)

// EtcdKind is the component kind of consensus (etcd) voters.
const EtcdKind = "etcd"

// ComponentInstance is one lossable unit of a component kind, addressed by
// its canonical ID (also the identifier used in case labels and reports).
type ComponentInstance struct {
	Kind string
	ID   string
}

// Instances lists every component instance the topology can lose, in stable
// order: etcd voters, then router instances, then extra components declared
// outside the topology. Kinds with no instances produce nothing (they simply
// cannot be selected).
func Instances(t topology.Topology, extras []config.ExtraComponent) []ComponentInstance {
	var out []ComponentInstance
	for _, m := range t.Consensus {
		out = append(out, ComponentInstance{Kind: EtcdKind, ID: "etcd/" + m.Name})
	}
	addZoned := func(kind, name string, zones map[string]int) {
		for _, zone := range sortedKeys(zones) {
			for i := 0; i < zones[zone]; i++ {
				id := kind + "/" + name + "/" + zone
				if i > 0 {
					id += fmt.Sprintf("#%d", i)
				}
				out = append(out, ComponentInstance{Kind: kind, ID: id})
			}
		}
	}
	for _, r := range t.Routers {
		addZoned(r.Kind, r.Name, r.Instances)
	}
	for _, e := range extras {
		if e.Kind == "" {
			continue
		}
		addZoned(e.Kind, e.Name, e.Instances)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Case is a fully resolved failure case: exactly which zones, nodes, and
// component instances are lost, and whether the case takes the primary out
// of the cluster.
type Case struct {
	Scenario string
	// Label is the human-readable name of the loss, e.g. "eu-west-1a",
	// "db-1+pgbouncer/pgb-a/eu-west-1a".
	Label string

	// Zones are the zones the case loses directly; every node inside them
	// is also lost and appears in Nodes.
	Zones []string
	// Nodes is the complete set of lost nodes: the nodes the selectors
	// named directly, plus every node inside a lost zone.
	Nodes []string
	// Components is the set of lost component instance IDs.
	Components []string

	// PrimaryLost reports whether the case takes the primary out of the
	// cluster, per the topology's primary placement.
	PrimaryLost bool
}

// ZoneLost reports whether the case directly loses the named zone.
func (c Case) ZoneLost(z string) bool { return contains(c.Zones, z) }

// NodeLost reports whether the named node is lost (directly or via a zone).
func (c Case) NodeLost(name string) bool { return contains(c.Nodes, name) }

// ComponentLost reports whether the named component instance is lost.
func (c Case) ComponentLost(id string) bool { return contains(c.Components, id) }

// key is the dedup identity of a case: its resolved loss set.
func (c Case) key() string {
	nodes := append([]string(nil), c.Nodes...)
	sort.Strings(nodes)
	comps := append([]string(nil), c.Components...)
	sort.Strings(comps)
	return strings.Join(nodes, "|") + "\x00" + strings.Join(comps, "|")
}

// CapExceeded reports that scenario expansion exceeded limits.max_cases.
type CapExceeded struct {
	Scenario string
	Total    int
	Cap      int
}

func (e *CapExceeded) Error() string {
	return fmt.Sprintf("scenario %q expands the policy to %d cases, exceeding limits.max_cases=%d; raise the cap or narrow the scenario",
		e.Scenario, e.Total, e.Cap)
}

// Expand expands every scenario in the policy against the topology. The
// result is keyed by scenario name and each scenario's cases are in stable
// order. Expansion is deterministic, complete (every named value yields a
// case) and idempotent (re-expanding an already-resolved loss set yields
// the same case).
func Expand(p *config.Policy, t topology.Topology) (map[string][]Case, error) {
	comps := Instances(t, p.Cluster.ExtraComponents)
	out := make(map[string][]Case, len(p.Scenarios))
	total := 0
	for _, sc := range p.Scenarios {
		cases, err := Cases(sc, t, comps)
		if err != nil {
			return nil, err
		}
		total += len(cases)
		if total > p.Limits.MaxCases {
			return nil, &CapExceeded{Scenario: sc.Name, Total: total, Cap: p.Limits.MaxCases}
		}
		out[sc.Name] = cases
	}
	return out, nil
}

// Cases expands one scenario's loss selectors against the topology.
func Cases(sc config.Scenario, t topology.Topology, comps []ComponentInstance) ([]Case, error) {
	if len(sc.Lose.Selectors) == 0 {
		return nil, fmt.Errorf("scenario %q has no loss selectors", sc.Name)
	}

	var options [][]partial
	for _, sel := range sc.Lose.Selectors {
		ps, err := expandSelector(sc.Name, sel, t, comps)
		if err != nil {
			return nil, err
		}
		options = append(options, ps)
	}

	// Cross product of the per-selector option lists.
	losses := []partial{{}}
	for _, opt := range options {
		next := make([]partial, 0, len(losses)*len(opt))
		for _, a := range losses {
			for _, b := range opt {
				next = append(next, merge(a, b))
			}
		}
		losses = next
	}

	// Resolve against the topology, collapse duplicates, and sort.
	seen := make(map[string]bool, len(losses))
	cases := make([]Case, 0, len(losses))
	for _, l := range losses {
		c := resolve(sc.Name, l, t)
		if seen[c.key()] {
			continue
		}
		seen[c.key()] = true
		cases = append(cases, c)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].key() < cases[j].key() })
	return cases, nil
}

// partial is an unresolved loss set from one selector.
type partial struct {
	zones      []string
	nodes      []string
	components []string
}

func merge(a, b partial) partial {
	return partial{
		zones:      union(a.zones, b.zones),
		nodes:      union(a.nodes, b.nodes),
		components: union(a.components, b.components),
	}
}

func expandSelector(sc string, sel config.Selector, t topology.Topology, comps []ComponentInstance) ([]partial, error) {
	switch sel.Kind() {
	case "zone":
		return zoneOptions(sc, sel.Zone, t)
	case "node":
		return nodeOptions(sc, sel.Node, t)
	case "component":
		return componentOptions(sc, sel.Component, sel.Count, comps)
	default:
		return nil, fmt.Errorf("scenario %q: lose selector names no zone, node, or component", sc)
	}
}

func zoneOptions(sc, zone string, t topology.Topology) ([]partial, error) {
	if zone == "any" {
		zones := t.Zones()
		if len(zones) == 0 {
			return nil, fmt.Errorf("scenario %q: zone selector uses \"any\" but the topology declares no zones", sc)
		}
		out := make([]partial, 0, len(zones))
		for _, z := range zones {
			out = append(out, partial{zones: []string{z}})
		}
		return out, nil
	}
	if !contains(t.Zones(), zone) {
		return nil, fmt.Errorf("scenario %q: zone %q is not declared in the topology", sc, zone)
	}
	return []partial{{zones: []string{zone}}}, nil
}

func nodeOptions(sc, node string, t topology.Topology) ([]partial, error) {
	switch node {
	case "primary":
		primary, ok := t.Primary()
		if !ok {
			return nil, fmt.Errorf("scenario %q: node selector uses \"primary\" but the topology declares no primary node", sc)
		}
		return []partial{{nodes: []string{primary.Name}}}, nil
	case "replica":
		sbs := t.Standbys()
		if len(sbs) == 0 {
			return nil, fmt.Errorf("scenario %q: node selector uses \"replica\" but the topology declares no standby nodes", sc)
		}
		out := make([]partial, 0, len(sbs))
		for _, n := range sbs {
			out = append(out, partial{nodes: []string{n.Name}})
		}
		return out, nil
	case "any":
		names := t.NodeNames()
		if len(names) == 0 {
			return nil, fmt.Errorf("scenario %q: node selector uses \"any\" but the topology declares no nodes", sc)
		}
		out := make([]partial, 0, len(names))
		for _, n := range names {
			out = append(out, partial{nodes: []string{n}})
		}
		return out, nil
	default:
		if _, ok := t.FindNode(node); !ok {
			return nil, fmt.Errorf("scenario %q: node %q is not declared in the topology", sc, node)
		}
		return []partial{{nodes: []string{node}}}, nil
	}
}

func componentOptions(sc, kind string, count int, comps []ComponentInstance) ([]partial, error) {
	if count <= 0 {
		count = 1
	}
	var inst []string
	for _, c := range comps {
		if c.Kind == kind {
			inst = append(inst, c.ID)
		}
	}
	if len(inst) == 0 {
		return nil, fmt.Errorf("scenario %q: component kind %q has no declared instances", sc, kind)
	}
	if count > len(inst) {
		return nil, fmt.Errorf("scenario %q: component kind %q declares %d instances, but the selector loses %d", sc, kind, len(inst), count)
	}
	out := make([]partial, 0, len(combinations(inst, count)))
	for _, combo := range combinations(inst, count) {
		out = append(out, partial{components: combo})
	}
	return out, nil
}

// combinations returns all k-element subsets of items in stable
// lexicographic order.
func combinations(items []string, k int) [][]string {
	var out [][]string
	var rec func(start int, cur []string)
	rec = func(start int, cur []string) {
		if len(cur) == k {
			out = append(out, append([]string(nil), cur...))
			return
		}
		for i := start; i <= len(items)-(k-len(cur)); i++ {
			rec(i+1, append(cur, items[i]))
		}
	}
	rec(0, nil)
	return out
}

// resolve turns an unresolved loss set into a Case against the topology:
// zones expand to their nodes, the label is built from the named parts, and
// primary placement decides whether the primary is lost.
func resolve(sc string, l partial, t topology.Topology) Case {
	zones := uniqueSorted(l.zones)
	comps := uniqueSorted(l.components)

	nodes := make(map[string]struct{}, len(l.nodes))
	for _, n := range l.nodes {
		nodes[n] = struct{}{}
	}
	zoneNode := make(map[string]bool, len(zones))
	for _, z := range zones {
		for _, n := range t.NodesInZone(z) {
			nodes[n.Name] = struct{}{}
			zoneNode[n.Name] = true
		}
	}
	nodeList := make([]string, 0, len(nodes))
	for n := range nodes {
		nodeList = append(nodeList, n)
	}
	sort.Strings(nodeList)

	// Label: the parts the selectors named, minus nodes subsumed by a lost
	// zone (e.g. {zone a, node x in a} labels "a", not "a+x").
	labelParts := make([]string, 0, len(zones)+len(l.nodes)+len(comps))
	labelParts = append(labelParts, zones...)
	for _, n := range l.nodes {
		if !zoneNode[n] {
			labelParts = append(labelParts, n)
		}
	}
	labelParts = append(labelParts, comps...)
	sort.Strings(labelParts)

	return Case{
		Scenario:    sc,
		Label:       strings.Join(labelParts, "+"),
		Zones:       zones,
		Nodes:       nodeList,
		Components:  comps,
		PrimaryLost: primaryLost(l, t),
	}
}

func primaryLost(l partial, t topology.Topology) bool {
	primary, hasPrimary := t.Primary()

	if len(l.zones) > 0 {
		// PrimaryAny: a lost zone is assumed to have held the primary, so
		// every zone-loss case counts as losing it.
		if t.PrimaryPlacement != topology.PrimaryCurrent {
			return true
		}
		// PrimaryCurrent: only a zone that actually contains the declared
		// primary loses it.
		if !hasPrimary {
			return false
		}
		for _, z := range l.zones {
			for _, n := range t.NodesInZone(z) {
				if n.Name == primary.Name {
					return true
				}
			}
		}
		return false
	}
	return hasPrimary && contains(l.nodes, primary.Name)
}

func uniqueSorted(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func union(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range append(append([]string(nil), a...), b...) {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func contains(vs []string, v string) bool {
	for _, x := range vs {
		if x == v {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
