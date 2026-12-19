package bedrock

import (
	"bytes"
	"fmt"
	"io"

	"celler/layer_storage"
)

const networkRepeatWidth = 0x7f

// NetworkSection 保存 v8 或 v9 网络 subchunk 的方块层数据。
type NetworkSection struct {
	Version          byte
	SubChunkIndex    int8 // v9 为有符号 section Y，v8 为 0。
	HasSubChunkIndex bool
	// Layers 按 X-Z-Y 顺序保存运行时 ID 或方块哈希；重复标记共享前一层调色板与索引切片。
	Layers []*layer_storage.Palette[uint32]
	// Remaining 指向输入中最后一个方块层之后的剩余字节（如方块实体 NBT）。
	Remaining []byte
}

// DecodeNetworkSection 解码一个网络 subchunk 的运行时调色板；
// 调用方可继续从 Remaining 解码尾部方块实体 NBT。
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
		if width == networkRepeatWidth {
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
		ids[i] = uint32(id) // 完整保留 32 位方块哈希。
	}
	p := new(layer_storage.Palette[uint32])
	p.Fill(width, ids[0])
	p.SetPalette(ids)
	p.Data = words
	// 调色板填满索引空间时，所有位组合都合法。
	if count < 1<<width {
		if err := validatePaletteIndices(p, int(count)); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// 网络调色板大小和条目 ID 使用有符号 ZigZag varint32 编码。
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

// ToSection 将每个网络调色板条目解析为带版本的持久 Bedrock 方块。
// 返回的所有层相互独立、可安全修改；v8 若需高度信息请由调用方结合区块元数据设置 Y。
func (s *NetworkSection) ToSection(resolve func(uint32) (Block, bool)) (*Section, error) {
	if s == nil {
		return nil, fmt.Errorf("nil network section")
	}
	return s.ToRuntimeSection(int32(s.SubChunkIndex)).ToSection(resolve)
}
