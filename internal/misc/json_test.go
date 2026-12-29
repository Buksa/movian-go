package misc

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestJSONStrReadCharUTF8(t *testing.T) {
	tests := []struct {
		name string
		text string
		pos  int
		want int
		end  int
	}{
		{name: "ASCII", text: "x", pos: 0, want: 'x', end: 1},
		{name: "valid two-byte", text: "\u00e9", pos: 0, want: '\u00e9', end: 2},
		{name: "valid four-byte", text: "\U0001f642", pos: 0, want: 0x1f642, end: 4},
		{name: "broken continuation", text: string([]byte{0xe2, 'x'}), pos: 0, want: 0xfffd, end: 1},
		{name: "cut off", text: string([]byte{0xe2, 0x82}), pos: 0, want: 0xfffd, end: 2},
		{name: "near end", text: "abcd\u00e9", pos: 4, want: '\u00e9', end: 6},
		{name: "escape uppercase", text: `\u00AB`, pos: 0, want: 0xab, end: 6},
		{name: "escape lowercase", text: `\u00ab`, pos: 0, want: 0xab, end: 6},
		{name: "escape uppercase F", text: `\uFFFD`, pos: 0, want: 0xfffd, end: 6},
	}

	p := &jsonParser{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p.s = tt.text
			got, end := p.strReadChar(tt.pos)
			if got != tt.want || end != tt.end {
				t.Fatalf("strReadChar(%q, %d) = (%#x, %d), want (%#x, %d)", tt.text, tt.pos, got, end, tt.want, tt.end)
			}
		})
	}
}

func TestJSONStrReadCharMatchesUnboundedDecoder(t *testing.T) {
	rng := rand.New(rand.NewPCG(177, 0))
	p := &jsonParser{}
	for range 10_000 {
		data := make([]byte, rng.IntN(40))
		for j := range data {
			data[j] = byte(rng.IntN(256))
			if data[j] == '\\' || data[j] == 0 {
				data[j] = 'x'
			}
		}
		p.s = string(data)
		for pos := range p.s {
			got, end := p.strReadChar(pos)
			b := []byte(p.s[pos:])
			want := Utf8Get(&b)
			wantEnd := len(p.s) - len(b)
			if got != want || end != wantEnd {
				t.Fatalf("input %x at %d: got (%#x, %d), want (%#x, %d)", data, pos, got, end, want, wantEnd)
			}
		}
	}
}

func TestJSONParseStringAllocations(t *testing.T) {
	p := &jsonParser{s: `"` + strings.Repeat("x", 1<<20) + `"`}
	allocs := testing.AllocsPerRun(1, func() {
		got, _, status := p.parseString(0)
		if status != jsonOK || len(got) != 1<<20 {
			panic("parseString failed")
		}
	})
	if allocs > 64 {
		t.Fatalf("parsing 1 MiB string allocated %.0f objects, want at most 64", allocs)
	}
}

func TestJSONDeserializeBoundsNestingDepth(t *testing.T) {
	jd := &JSONDeserializer{
		CreateMap:  func(any) any { return new(struct{}) },
		CreateList: func(any) any { return new(struct{}) },
		DestroyObj: func(any, any) {},
		AddObj:     func(any, any, string, any) {},
		AddString:  func(any, any, string, string) {},
		AddLong:    func(any, any, string, int64) {},
		AddDouble:  func(any, any, string, float64) {},
		AddBool:    func(any, any, string, int) {},
		AddNull:    func(any, any, string) {},
	}

	valid := strings.Repeat("[", maxJSONDepth) + "0" + strings.Repeat("]", maxJSONDepth)
	if root, err := JSONDeserialize(valid, jd, nil); root == nil || err != "" {
		t.Fatalf("valid JSON at the depth limit failed: root=%v err=%q", root, err)
	}
	tooDeep := strings.Repeat("[", maxJSONDepth+1) + "0" + strings.Repeat("]", maxJSONDepth+1)
	if root, err := JSONDeserialize(tooDeep, jd, nil); root != nil || !strings.Contains(err, "Maximum JSON nesting depth exceeded") {
		t.Fatalf("JSON over the depth limit returned root=%v err=%q", root, err)
	}

	root, err := JSONDeserialize(strings.Repeat("[", 10*1024*1024), jd, nil)
	if root != nil {
		t.Fatalf("deep malformed JSON returned root %v", root)
	}
	if !strings.Contains(err, "Maximum JSON nesting depth exceeded") {
		t.Fatalf("deep malformed JSON failed unexpectedly: %q", err)
	}
}
