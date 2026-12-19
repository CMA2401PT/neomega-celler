package bedrock

import (
	"fmt"

	"celler/layer_storage"
)

// RuntimeSection stores a subchunk's runtime block palettes (network block hashes
// or runtime IDs) in X-Z-Y order without wire-decoding fields like Remaining.
type RuntimeSection struct {
	Y       int32
	Version byte
	Layers  []*layer_storage.Palette[uint32]
}

// ToRuntimeSection converts a decoded network subchunk into a RuntimeSection.
// For v9 subchunks the embedded SubChunkIndex is used; for v8, fallbackY is used.
func (s *NetworkSection) ToRuntimeSection(fallbackY int32) *RuntimeSection {
	if s == nil {
		return nil
	}
	y := fallbackY
	if s.HasSubChunkIndex {
		y = int32(s.SubChunkIndex)
	}
	layers := make([]*layer_storage.Palette[uint32], len(s.Layers))
	copy(layers, s.Layers)
	return &RuntimeSection{
		Y:       y,
		Version: s.Version,
		Layers:  layers,
	}
}

// ToSection resolves each runtime palette entry to a persistent versioned Bedrock Block.
// All output layers are independently editable.
func (s *RuntimeSection) ToSection(resolve func(uint32) (Block, bool)) (*Section, error) {
	if s == nil {
		return nil, fmt.Errorf("nil runtime section")
	}
	if len(s.Layers) > 0 && resolve == nil {
		return nil, fmt.Errorf("missing runtime block resolver")
	}
	out := &Section{Version: s.Version, Y: s.Y, Layers: make([]*Layer, len(s.Layers))}
	for i, src := range s.Layers {
		if src == nil {
			return nil, fmt.Errorf("layer %d: missing layer storage", i)
		}
		blocks := make([]Block, src.LastPaletteIdx+1)
		for j := range blocks {
			id := src.Palette[j]
			block, ok := resolve(id)
			if !ok {
				return nil, fmt.Errorf("layer %d palette entry %d: unknown runtime block ID %#x", i, j, id)
			}
			blocks[j] = block
		}
		p := new(layer_storage.Palette[Block])
		p.Fill(int(src.Level), blocks[0])
		p.SetPalette(blocks)
		copy(p.Data, src.Data)
		out.Layers[i] = &Layer{Blocks: p}
	}
	return out, nil
}

// ToRuntimeSection resolves each persistent Bedrock Block palette entry to a runtime ID.
// All output layers are independently editable.
func (s *Section) ToRuntimeSection(resolve func(Block) (uint32, bool)) (*RuntimeSection, error) {
	if s == nil {
		return nil, fmt.Errorf("nil section")
	}
	if resolve == nil {
		return nil, fmt.Errorf("missing block resolver")
	}
	out := &RuntimeSection{Y: s.Y, Version: s.Version, Layers: make([]*layer_storage.Palette[uint32], len(s.Layers))}
	for i, layer := range s.Layers {
		if layer == nil || layer.Blocks == nil {
			return nil, fmt.Errorf("layer %d: missing layer storage", i)
		}
		src := layer.Blocks
		palette := src.GetUsedPalette()
		ids := make([]uint32, len(palette))
		for j, block := range palette {
			id, ok := resolve(block)
			if !ok {
				return nil, fmt.Errorf("layer %d palette entry %d: unresolved block %s", i, j, block.State)
			}
			ids[j] = id
		}
		p := new(layer_storage.Palette[uint32])
		p.Fill(int(src.Level), ids[0])
		p.SetPalette(ids)
		copy(p.Data, src.Data)
		out.Layers[i] = p
	}
	return out, nil
}
