package bedrock

import (
	"testing"

	"celler/layer_storage"
	"neomega-blocks/ir"
)

func TestRuntimeSectionRoundTrip(t *testing.T) {
	air := Block{State: ir.IRBlock("minecraft:air []"), Version: 0x01153c21}
	stone := Block{State: ir.IRBlock("minecraft:stone []"), Version: 0x01153c21}
	airID, stoneID := air.State.Hash(), stone.State.Hash()

	p := layer_storage.MakePaletteStorage(airID)
	p.Set(layer_storage.At(3, 5, 7), stoneID)

	net := &NetworkSection{
		Version:          9,
		SubChunkIndex:    -2,
		HasSubChunkIndex: true,
		Layers:           []*layer_storage.Palette[uint32]{p},
		Remaining:        []byte{1, 2, 3},
	}

	rt := net.ToRuntimeSection(10)
	if rt.Y != -2 || rt.Version != 9 || len(rt.Layers) != 1 {
		t.Fatalf("unexpected RuntimeSection: %+v", rt)
	}

	// v8 falls back to caller-provided Y.
	netV8 := &NetworkSection{Version: 8, Layers: []*layer_storage.Palette[uint32]{p}}
	if rtV8 := netV8.ToRuntimeSection(4); rtV8.Y != 4 || rtV8.Version != 8 {
		t.Fatalf("unexpected v8 RuntimeSection: %+v", rtV8)
	}

	disk, err := rt.ToSection(func(id uint32) (Block, bool) {
		switch id {
		case airID:
			return air, true
		case stoneID:
			return stone, true
		default:
			return Block{}, false
		}
	})
	if err != nil {
		t.Fatalf("ToSection: %v", err)
	}
	raw, err := disk.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	decoded, err := DecodeSection(raw, -2)
	if err != nil {
		t.Fatalf("DecodeSection: %v", err)
	}
	back, err := decoded.ToRuntimeSection(func(b Block) (uint32, bool) {
		return b.State.Hash(), true
	})
	if err != nil {
		t.Fatalf("ToRuntimeSection: %v", err)
	}
	if back.Y != -2 || back.Version != 9 || len(back.Layers) != 1 {
		t.Fatalf("unexpected round-trip section: %+v", back)
	}
	if got := back.Layers[0].Get(layer_storage.At(3, 5, 7)); got != stoneID {
		t.Fatalf("block at (3,5,7) = %#x, want %#x", got, stoneID)
	}
	if got := back.Layers[0].Get(layer_storage.At(0, 0, 0)); got != airID {
		t.Fatalf("block at (0,0,0) = %#x, want %#x", got, airID)
	}
}
