package bedrock

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"celler/layer_storage"
)

func TestNetworkSectionEmpty(t *testing.T) {
	for _, tc := range []struct {
		raw []byte
		y   int8
	}{
		{[]byte{8, 0, 0xaa}, 0},
		{[]byte{9, 0, 0xfc, 0xaa}, -4},
		{[]byte{9, 0, 0, 0xaa}, 0},
	} {
		s, err := DecodeNetworkSection(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Layers) != 0 || s.Version != tc.raw[0] || s.HasSubChunkIndex != (s.Version == 9) || s.SubChunkIndex != tc.y {
			t.Fatalf("unexpected empty section %+v", s)
		}
		if !bytes.Equal(s.Remaining, []byte{0xaa}) || &s.Remaining[0] != &tc.raw[len(tc.raw)-1] {
			t.Fatalf("unexpected remainder %x", s.Remaining)
		}
		mapped, err := s.ToSection(nil)
		if err != nil || len(mapped.Layers) != 0 || mapped.Y != int32(tc.y) || mapped.Version != s.Version {
			t.Fatalf("empty section mapped to %+v, %v", mapped, err)
		}
	}
}

func TestNetworkSectionUniformHashes(t *testing.T) {
	// Literal ZigZag encodings of -1, MinInt32, MaxInt32 and +1. Each
	// header is followed immediately by its single value (no size field).
	raw := []byte{9, 4, 0xfc,
		1, 1,
		1, 0xff, 0xff, 0xff, 0xff, 0x0f,
		1, 0xfe, 0xff, 0xff, 0xff, 0x0f,
		1, 2,
		0x0a, 0, 0,
	}
	s, err := DecodeNetworkSection(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint32{0xffffffff, 0x80000000, 0x7fffffff, 1}
	if s.SubChunkIndex != -4 || len(s.Layers) != len(want) || !bytes.Equal(s.Remaining, []byte{0x0a, 0, 0}) {
		t.Fatalf("unexpected section %+v", s)
	}
	for i, id := range want {
		p := s.Layers[i]
		if len(p.Data) != 0 || p.Get(layer_storage.At(15, 15, 15)) != id {
			t.Fatalf("layer %d: want uniform %#x, got %+v", i, id, p)
		}
	}
}

// Pack each little-endian word separately. Unused bits at its high end and
// unused slots in the final word are padding, even when they are non-zero.
func networkLayerFixture(width int, palette []uint32, index func(int) int) []byte {
	data := []byte{byte(width<<1 | 1)}
	perWord := 32 / width
	mask := uint32(1<<width - 1)
	for start := 0; start < 4096; start += perWord {
		word := ^uint32(0)
		for slot := 0; slot < perWord && start+slot < 4096; slot++ {
			shift := slot * width
			word &^= mask << shift
			word |= uint32(index(start+slot)) << shift
		}
		data = binary.LittleEndian.AppendUint32(data, word)
	}
	data = binary.AppendVarint(data, int64(len(palette)))
	for _, id := range palette {
		data = binary.AppendVarint(data, int64(int32(id)))
	}
	return data
}

func TestNetworkSectionPackedWidths(t *testing.T) {
	for _, width := range []int{1, 2, 3, 4, 5, 6, 8, 16} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			palette := make([]uint32, min(1<<width, 4096))
			for i := range palette {
				palette[i] = 0x81234567 + uint32(i)
			}
			index := func(i int) int { return (i*37 + i/16 + 1) % len(palette) }
			raw := append([]byte{8, 1}, networkLayerFixture(width, palette, index)...)
			s, err := DecodeNetworkSection(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Layers) != 1 || len(s.Remaining) != 0 || s.HasSubChunkIndex {
				t.Fatalf("unexpected section framing")
			}
			for x := range 16 {
				for y := range 16 {
					for z := range 16 {
						pos := layer_storage.At(x, y, z)
						want := palette[index(256*x+16*z+y)]
						if got := s.Layers[0].Get(pos); got != want {
							t.Fatalf("at %v: got %#x, want %#x", pos, got, want)
						}
					}
				}
			}
		})
	}
}

func TestNetworkSectionToSection(t *testing.T) {
	const hash = 0xf1234567
	// Stone and water occupy different positions in the two physical layers.
	raw := []byte{9, 2, 0xfc}
	for i, id := range []uint32{hash, 13} {
		target := []int{0x275, 0x257}[i]
		raw = append(raw, networkLayerFixture(1, []uint32{0, id}, func(index int) int {
			if index == target {
				return 1
			}
			return 0
		})...)
	}
	tail := []byte{0x0a, 0x01, 0xff, 0}
	raw = append(raw, tail...)
	s, err := DecodeNetworkSection(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.Remaining, tail) || &s.Remaining[0] != &raw[len(raw)-len(tail)] {
		t.Fatalf("unexpected remainder %x", s.Remaining)
	}
	blocks := map[uint32]Block{
		0:    {State: "minecraft:air []", Version: 1},
		hash: {State: "minecraft:stone []", Version: 2},
		13:   {State: "minecraft:water []", Version: 3},
	}
	mapped, err := s.ToSection(func(id uint32) (Block, bool) {
		b, ok := blocks[id]
		return b, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := mapped.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeSection(encoded, -4)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []*Section{mapped, back} {
		if len(section.Layers) != 2 || section.Y != -4 || section.Version != 9 {
			t.Fatalf("unexpected mapped header %+v", section)
		}
		for x := range 16 {
			for y := range 16 {
				for z := range 16 {
					p := layer_storage.At(x, y, z)
					base, fluid := blocks[0], blocks[0]
					if x == 2 && y == 5 && z == 7 {
						base = blocks[hash]
					}
					if x == 2 && y == 7 && z == 5 {
						fluid = blocks[13]
					}
					if section.Layers[0].Blocks.Get(p) != base || section.Layers[1].Blocks.Get(p) != fluid {
						t.Fatalf("incorrect mapped blocks at %v", p)
					}
				}
			}
		}
	}
	mapped.Layers[0].Blocks.Set(layer_storage.At(2, 5, 7), blocks[0])
	if s.Layers[0].Get(layer_storage.At(2, 5, 7)) != hash {
		t.Fatal("mapped edit changed network indices")
	}
	delete(blocks, 13)
	if partial, err := s.ToSection(func(id uint32) (Block, bool) {
		b, ok := blocks[id]
		return b, ok
	}); partial != nil || err == nil || !strings.Contains(err.Error(), "layer 1 palette entry 1") {
		t.Fatalf("missing water layer mapping: got %v, %v", partial, err)
	}
}

func TestNetworkSectionRepeat(t *testing.T) {
	raw := []byte{8, 4, 1, 2, 0xff, 0xff, 1, 4, 0xaa}
	s, err := DecodeNetworkSection(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Layers) != 4 || s.Layers[0] != s.Layers[1] || s.Layers[1] != s.Layers[2] ||
		s.Layers[2].Default() != 1 || s.Layers[3].Default() != 2 || !bytes.Equal(s.Remaining, []byte{0xaa}) {
		t.Fatalf("incorrect repeat or remainder")
	}
	mapped, err := s.ToSection(func(id uint32) (Block, bool) { return Block{Version: int32(id)}, true })
	if err != nil {
		t.Fatal(err)
	}
	p := layer_storage.At(1, 2, 3)
	mapped.Layers[1].Blocks.Set(p, Block{Version: 99})
	if mapped.Layers[0].Blocks.Get(p).Version != 1 || mapped.Layers[2].Blocks.Get(p).Version != 1 {
		t.Fatal("mapped repeat aliases another layer")
	}
}

func TestNetworkSectionInvalid(t *testing.T) {
	words := append([]byte{8, 1, 3}, make([]byte, 512)...)
	badIndex := bytes.Clone(words)
	badIndex[len(badIndex)-1] = 0x80 // Last of 4096 indices exceeds a one-entry palette.
	for _, tc := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"version", []byte{1}, "version"},
		{"width7", []byte{8, 1, 15}, "width 7"},
		{"width17", []byte{8, 1, 35}, "width 17"},
		{"persistent", []byte{9, 1, 0, 0}, "persistent NBT"},
		{"persistent after runtime", []byte{8, 2, 1, 6, 2}, "layer 1: persistent NBT"},
		{"first repeat", []byte{8, 1, 0xff}, "first block layer"},
		{"zero size", append(bytes.Clone(words), 0), "palette size"},
		{"negative size", append(bytes.Clone(words), 1), "palette size"},
		{"oversize", append(bytes.Clone(words), 6), "palette size"},
		{"size overflow", append(bytes.Clone(words), 0x80, 0x80, 0x80, 0x80, 0x10), "overflow"},
		{"entry overflow", []byte{8, 1, 1, 0xff, 0xff, 0xff, 0xff, 0x10}, "overflow"},
		{"six byte entry", []byte{8, 1, 1, 0x80, 0x80, 0x80, 0x80, 0x80, 0}, "overflow"},
		{"index outside palette", append(badIndex, 2, 0), "index out of range at 4095"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := DecodeNetworkSection(tc.raw)
			if s != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, %v; want error containing %q", s, err, tc.want)
			}
		})
	}
	// Every proper prefix cuts off a required field, including the final
	// multi-byte palette entry of the second layer.
	raw := []byte{9, 2, 0xfc, 1, 0}
	raw = append(raw, networkLayerFixture(1, []uint32{0, 0x80000000}, func(i int) int { return i % 2 })...)
	for n := range len(raw) {
		if s, err := DecodeNetworkSection(raw[:n]); err == nil || s != nil {
			t.Fatalf("accepted truncated payload of length %d", n)
		}
	}
}
