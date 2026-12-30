package prop

import "testing"

func proxyProp(pm *PropManager, name string) *Prop {
	p := NewStandaloneProp(name)
	p.manager = pm
	p.propType = PropTypeProxy
	return p
}

func TestPropWindowProxySourceWindowLifecycle(t *testing.T) {
	pm := NewPropManager()
	dst := pm.CreateRoot("window")
	src := proxyProp(pm, "remote-nodes")
	var logs []string
	pm.SetLogCallback(func(format string, args ...any) { logs = append(logs, format) })
	pw := pm.PropWindowCreate(dst, src, 1, 3, 0)
	pw.srcCb(nil, EventAddChild, "invalid-network-argument")
	if len(logs) != 1 {
		t.Fatalf("malformed event logs = %v, want one diagnostic", logs)
	}
	rows := make([]*Prop, 5)
	for i := range rows {
		rows[i] = proxyProp(pm, "row-"+string(rune('0'+i)))
		src.FireEvent(EventAddChild, rows[i])
	}
	if got := linkedOrigins(dst.GetChildren()); len(got) != 3 || got[0] != "row-1" || got[1] != "row-2" || got[2] != "row-3" {
		t.Fatalf("window children = %v, want rows 1 through 3", got)
	}

	// Deletes remove only the projected row; they do not refill the window.
	src.FireEvent(EventDelChild, rows[2])
	if got := linkedOrigins(dst.GetChildren()); len(got) != 2 || got[0] != "row-1" || got[1] != "row-3" {
		t.Fatalf("children after in-window delete = %v, want [row-1 row-3]", got)
	}
	src.FireEvent(EventDelChild, rows[0])
	if got := linkedOrigins(dst.GetChildren()); len(got) != 2 || got[0] != "row-1" || got[1] != "row-3" {
		t.Fatalf("children after before-window delete = %v, want [row-1 row-3]", got)
	}

	src.FireEvent(EventSetVoid)
	if got := dst.GetChildren(); len(got) != 0 {
		t.Fatalf("children after clear = %v, want empty", propNames(got))
	}
	before := proxyProp(pm, "before-window-after-clear")
	src.FireEvent(EventAddChild, before)
	next := proxyProp(pm, "after-clear")
	src.FireEvent(EventAddChild, next)
	if got := linkedOrigins(dst.GetChildren()); len(got) != 1 || got[0] != "after-clear" {
		t.Fatalf("children after re-add = %v, want [after-clear]", got)
	}
	for _, row := range rows {
		if row.IsDestroyed() {
			t.Fatalf("window destroyed source row %q", row.GetName())
		}
	}
	pw.Destroy()
	if src.IsDestroyed() {
		t.Fatal("destroying window destroyed proxied source")
	}
}

func TestPropWindowDeleteDoesNotRefillOrRewind(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "remote"}[remote], func(t *testing.T) {
			pm := NewPropManager()
			src := pm.CreateRoot("source")
			if remote {
				src = proxyProp(pm, "source")
			}
			dst := pm.CreateRoot("window")
			pw := pm.PropWindowCreate(dst, src, 0, 3, 0)
			rows := make([]*Prop, 4)
			for i := range rows {
				rows[i] = pm.CreateRoot("row")
				if remote {
					rows[i] = proxyProp(pm, "row")
					src.FireEvent(EventAddChild, rows[i])
				} else {
					pm.SetParentEx(rows[i], src, nil, "")
				}
			}
			if remote {
				src.FireEvent(EventDelChild, rows[0])
				src.FireEvent(EventAddChild, proxyProp(pm, "late"))
			} else {
				pm.Destroy0(rows[0])
				pm.SetParentEx(pm.CreateRoot("late"), src, nil, "")
			}
			if got := dst.GetChildren(); len(got) != 2 || got[0].GetOriginator() != rows[1] || got[1].GetOriginator() != rows[2] {
				t.Fatalf("window after deletion and append = %v, want rows 1 and 2", got)
			}
			pw.Destroy()
		})
	}
}

func TestLinkLocalSourceToProxyTargetIsRejectedAndLogged(t *testing.T) {
	pm := NewPropManager()
	var logs []string
	pm.SetLogCallback(func(format string, args ...any) { logs = append(logs, format) })
	src := pm.CreateRoot("local")
	dst := proxyProp(pm, "remote")
	if got := pm.Link(src, dst, nil, false, false); got != -1 {
		t.Fatalf("Link(local, proxy) = %d, want -1", got)
	}
	if len(logs) != 1 {
		t.Fatalf("link logs = %v, want one diagnostic", logs)
	}
}

func TestLinkProxySourceToLocalTargetIsRejectedAndLogged(t *testing.T) {
	pm := NewPropManager()
	var logs []string
	pm.SetLogCallback(func(format string, args ...any) { logs = append(logs, format) })
	src := proxyProp(pm, "remote")
	dst := pm.CreateRoot("local")
	if got := pm.Link(src, dst, nil, false, false); got != -1 {
		t.Fatalf("Link(proxy, local) = %d, want -1", got)
	}
	if len(logs) != 1 {
		t.Fatalf("link logs = %v, want one diagnostic", logs)
	}
}

type windowProxyNamer struct {
	pm    *PropManager
	calls [][]string
}

func (c *windowProxyNamer) ProxyGetByName(_ *Prop, names []string, _ bool) *Prop {
	c.calls = append(c.calls, append([]string(nil), names...))
	return proxyProp(c.pm, "remote-result")
}

func TestGetByNameResolvesWindowRowThroughProxy(t *testing.T) {
	pm := NewPropManager()
	conn := &windowProxyNamer{pm: pm}
	remote := proxyProp(pm, "remote")
	remote.SetProxyConnection(conn)
	window := pm.CreateRoot("window")
	row := pm.CreateEx(window, "row", nil, false, false)
	if pm.linkProxySource(remote, row) != 0 {
		t.Fatal("could not create proxy row projection")
	}

	if got := terminalProxyOriginator(row); got != remote {
		t.Fatalf("terminal proxy originator = %p, want %p", got, remote)
	}
	for _, follow := range []int{0, 1} {
		got := pm.GetByName([]string{"window", "row", "type"}, follow, []PropRoot{{P: window, Name: "window"}}, nil)
		if got == nil {
			t.Fatalf("GetByName follow=%d returned nil; calls=%v origin=%p", follow, conn.calls, terminalProxyOriginator(row))
		}
		pm.RefDec(got)
	}
	if len(conn.calls) != 2 || conn.calls[0][0] != "type" || conn.calls[1][0] != "type" {
		t.Fatalf("proxy paths = %v, want [type] for follow=0 and follow=1", conn.calls)
	}
	local := pm.GetByName([]string{"self"}, 0, []PropRoot{{P: row, Name: "self"}}, nil)
	if local != row {
		t.Fatalf("GetByName([self], follow=0) = %p, want local row %p", local, row)
	}
	pm.RefDec(local)
	var bareOrigins []*Prop
	bare := pm.GetByName([]string{"self"}, 1, []PropRoot{{P: row, Name: "self"}}, &bareOrigins)
	if bare == nil || bare == row || len(bareOrigins) != 1 || bareOrigins[0] != row {
		t.Fatalf("followed bare row = %v, origins = %v", bare, bareOrigins)
	}
	pm.RefDec(bare)
	var directOrigins []*Prop
	direct := pm.GetByName([]string{"self", "metadata", "title"}, 1, []PropRoot{{P: row, Name: "self"}}, &directOrigins)
	if direct == nil || len(directOrigins) != 1 || directOrigins[0] != row {
		t.Fatalf("direct window row lookup = %v, origins = %v", direct, directOrigins)
	}
	pm.RefDec(direct)
	var origins []*Prop
	got := pm.GetByName([]string{"window", "row", "url"}, 1, []PropRoot{{P: window, Name: "window"}}, &origins)
	if got == nil {
		t.Fatal("follow=1 reference did not resolve through proxy originator")
	}
	pm.RefDec(got)
	if len(origins) != 1 || origins[0] != row {
		t.Fatalf("follow=1 origin chain = %v, want projected row", origins)
	}
}

func TestPropWindowBeforeEventsKeepFirstRowsInOrder(t *testing.T) {
	pm := NewPropManager()
	dst := pm.CreateRoot("window")
	src := proxyProp(pm, "remote-nodes")
	pw := pm.PropWindowCreate(dst, src, 0, 3, 0)
	a, b, c, inserted := proxyProp(pm, "a"), proxyProp(pm, "b"), proxyProp(pm, "c"), proxyProp(pm, "inserted")
	src.FireEvent(EventAddChildVector, []*Prop{a, b, c})
	src.FireEvent(EventAddChildBefore, inserted, src, b)
	if got := linkedOrigins(dst.GetChildren()); len(got) != 3 || got[0] != "a" || got[1] != "inserted" || got[2] != "b" {
		t.Fatalf("window after add-before = %v, want [a inserted b]", got)
	}
	d, e := proxyProp(pm, "d"), proxyProp(pm, "e")
	src.FireEvent(EventAddChildVectorBefore, []*Prop{d, e}, a)
	if got := linkedOrigins(dst.GetChildren()); len(got) != 3 || got[0] != "d" || got[1] != "e" || got[2] != "a" {
		t.Fatalf("window after vector-before = %v, queue=%v, want [d e a]", got, linkedOrigins(func() []*Prop {
			out := make([]*Prop, len(pw.queue))
			for i, n := range pw.queue {
				out[i] = n.in
			}
			return out
		}()))
	}
	pw.Destroy()
}

func TestLinkProjectedProxyOriginatorIsRejectedAndLogged(t *testing.T) {
	pm := NewPropManager()
	var logs []string
	pm.SetLogCallback(func(format string, args ...any) { logs = append(logs, format) })
	remote := proxyProp(pm, "remote")
	row := pm.CreateRoot("row")
	if pm.linkProxySource(remote, row) != 0 {
		t.Fatal("could not create proxy row projection")
	}
	if got := pm.Link(row, pm.CreateRoot("target"), nil, false, false); got != -1 {
		t.Fatalf("Link(projected proxy row, local target) = %d, want -1", got)
	}
	if len(logs) != 1 {
		t.Fatalf("link logs = %v, want one diagnostic", logs)
	}
}

func linkedOrigins(props []*Prop) []string {
	out := make([]string, len(props))
	for i, p := range props {
		p.mu.RLock()
		origin := p.originator
		p.mu.RUnlock()
		if origin != nil {
			out[i] = origin.GetName()
		}
	}
	return out
}

func propNames(props []*Prop) []string {
	out := make([]string, len(props))
	for i, p := range props {
		out[i] = p.GetName()
	}
	return out
}
