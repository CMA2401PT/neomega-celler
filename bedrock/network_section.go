package bedrock

import (
	"bytes"
	"fmt"
	"io"

	"celler/layer_storage"
)

// NetworkSection holds the block layers of a v8 or v9 network subchunk.
type NetworkSection struct {
	Version          byte
	SubChunkIndex    int8 // Signed section Y in v9, zero in v8.
	HasSubChunkIndex bool
	// Layers stores runtime IDs or block hashes in X-Z-Y order. A repeat
	// marker shares the preceding palette and its packed indices.
	Layers []*layer_storage.Palette[uint32]
	// Remaining aliases the input immediately after the last block layer.
	Remaining []byte
}

// DecodeNetworkSection reads the runtime palettes of one network subchunk.
// The caller may decode trailing block entity NBT from Remaining.
func DecodeNetworkSection(data []byte) (*NetworkSection, error) {
	r := bytes.NewReader(data)
	version, err := r.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("subchunk version: %w", err)
	}
	if version != 8 && version != 9 {
		return nil, fmt.Errorf("unsupported network subchunk version %d", version)
	}
	count, err := r.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("storage count: %w", err)
	}
	s := &NetworkSection{Version: version, HasSubChunkIndex: version == 9}
	if s.HasSubChunkIndex {
		y, err := r.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("subchunk index: %w", err)
		}
		s.SubChunkIndex = int8(y)
	}
	s.Layers = make([]*layer_storage.Palette[uint32], count)
	for i := range s.Layers {
		header, err := r.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("layer %d header: %w", i, err)
		}
		if header&1 == 0 {
			return nil, fmt.Errorf("layer %d: persistent NBT palette in network subchunk", i)
		}
		width := int(header >> 1)
		if width == 0x7f {
			if i == 0 {
				return nil, fmt.Errorf("first block layer cannot repeat a previous layer")
			}
			s.Layers[i] = s.Layers[i-1]
			continue
		}
		s.Layers[i], err = decodeNetworkLayer(r, width)
		if err != nil {
			return nil, fmt.Errorf("layer %d: %w", i, err)
		}
	}
	s.Remaining = data[len(data)-r.Len():]
	return s, nil
}

func decodeNetworkLayer(r *bytes.Reader, width int) (*layer_storage.Palette[uint32], error) {
	words, err := readWords(r, width)
	if err != nil {
		return nil, err
	}
	count := int32(1)
	if width != 0 {
		count, err = readNetworkVarint32(r)
		if err != nil {
			return nil, fmt.Errorf("palette size: %w", err)
		}
		if count <= 0 || count > 1<<width {
			return nil, fmt.Errorf("invalid palette size %d for width %d", count, width)
		}
	}
	if int(count) > r.Len() {
		return nil, fmt.Errorf("palette entries: %w", io.ErrUnexpectedEOF)
	}
	ids := make([]uint32, count)
	for i := range ids {
		id, err := readNetworkVarint32(r)
		if err != nil {
			return nil, fmt.Errorf("palette entry %d: %w", i, err)
		}
		ids[i] = uint32(id) // Preserve all 32 bits of a block hash.
	}
	p := new(layer_storage.Palette[uint32])
	p.Fill(width, ids[0])
	p.SetPalette(ids)
	p.Data = words
	// All bit patterns are valid when the palette fills the index space.
	if count < 1<<width {
		for i := range 4096 {
			if p.GetIndex(layer_storage.At(i>>8, i&15, i>>4&15)) >= int(count) {
				return nil, fmt.Errorf("palette index out of range at %d", i)
			}
		}
	}
	return p, nil
}

// Network palette sizes and IDs are signed ZigZag varint32 values.
func readNetworkVarint32(r *bytes.Reader) (int32, error) {
	var u uint32
	for shift := uint(0); ; shift += 7 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if shift == 28 && b > 0x0f {
			return 0, fmt.Errorf("varint32 overflow")
		}
		u |= uint32(b&0x7f) << shift
		if b&0x80 == 0 {
			return int32(u>>1) ^ -int32(u&1), nil
		}
	}
}

// ToSection resolves each palette entry to a versioned Bedrock block.
// All output layers are independently editable. For v8, set the returned
// section's Y from the enclosing chunk metadata when its position is needed.
func (s *NetworkSection) ToSection(resolve func(uint32) (Block, bool)) (*Section, error) {
	out := &Section{Version: s.Version, Y: int32(s.SubChunkIndex), Layers: make([]*Layer, len(s.Layers))}
	for i, src := range s.Layers {
		if src == nil {
			return nil, fmt.Errorf("layer %d: missing layer storage", i)
		}
		if resolve == nil {
			return nil, fmt.Errorf("missing network block resolver")
		}
		blocks := make([]Block, src.LastPaletteIdx+1)
		for j := range blocks {
			id := src.Palette[j]
			block, ok := resolve(id)
			if !ok {
				return nil, fmt.Errorf("layer %d palette entry %d: unknown network block ID %#x", i, j, id)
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
