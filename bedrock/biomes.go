package bedrock

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"

	"celler/layer_storage"
)

const (
	heightmapEntries   = 256
	heightmapBytes     = heightmapEntries * 2
	data2DLength       = heightmapBytes + heightmapEntries
	biomeInheritHeader = 0xff
)

// BiomeSection 保存单个 16³ 原生数值生物群系调色板；Values 为 nil 表示沿用上一 section。
// Runtime 记录磁盘上调色板头部的最低位。
type BiomeSection struct {
	Values  *layer_storage.Palette[int32]
	Runtime bool
}

// Biomes3D 按原生顺序保存 Data3D 记录；首个 section 的 Y 由维度高度定义决定，不在记录中存储。
type Biomes3D struct {
	Heights  [heightmapEntries]int16
	Sections []BiomeSection
}

type Biomes2D struct {
	Heights [heightmapEntries]int16
	Values  [heightmapEntries]byte
}

func (c *Chunk) Biomes2D() (Biomes2D, error) {
	data, ok := c.Records[string([]byte{TagData2D})]
	if !ok {
		return Biomes2D{}, fs.ErrNotExist
	}
	if len(data) != data2DLength {
		return Biomes2D{}, fmt.Errorf("invalid Data2D length")
	}
	var out Biomes2D
	if err := binary.Read(bytes.NewReader(data[:heightmapBytes]), binary.LittleEndian, &out.Heights); err != nil {
		return Biomes2D{}, err
	}
	copy(out.Values[:], data[heightmapBytes:])
	return out, nil
}
func (c *Chunk) SetBiomes2D(b Biomes2D) {
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, b.Heights)
	out.Write(b.Values[:])
	if c.Records == nil {
		c.Records = map[string][]byte{}
	}
	c.Records[string([]byte{TagData2D})] = out.Bytes()
}
func (c *Chunk) Biomes3D() (*Biomes3D, error) {
	data, ok := c.Records[string([]byte{TagData3D})]
	if !ok {
		return nil, fs.ErrNotExist
	}
	r := bytes.NewReader(data)
	out := &Biomes3D{}
	if err := binary.Read(r, binary.LittleEndian, &out.Heights); err != nil {
		return nil, err
	}
	for r.Len() > 0 {
		header, _ := r.ReadByte()
		if header == biomeInheritHeader {
			if len(out.Sections) == 0 {
				return nil, fmt.Errorf("first biome section cannot inherit")
			}
			out.Sections = append(out.Sections, BiomeSection{})
			continue
		}
		width := int(header >> 1)
		words, err := readWords(r, width)
		if err != nil {
			return nil, err
		}
		count := int32(1)
		if width != 0 {
			if err = binary.Read(r, binary.LittleEndian, &count); err != nil {
				return nil, err
			}
		}
		if count <= 0 || int64(count) > 1<<width {
			return nil, fmt.Errorf("invalid biome palette size")
		}
		values := make([]int32, count)
		if err = binary.Read(r, binary.LittleEndian, values); err != nil {
			return nil, err
		}
		palette := layer_storage.MakePaletteStorage(values[0])
		palette.Fill(width, values[0])
		palette.SetPalette(values)
		palette.Data = words
		if err := validatePaletteIndices(palette, int(count)); err != nil {
			return nil, fmt.Errorf("biome %w", err)
		}
		out.Sections = append(out.Sections, BiomeSection{Values: palette, Runtime: header&1 != 0})
	}
	return out, nil
}
func (c *Chunk) SetBiomes3D(b *Biomes3D) error {
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, b.Heights)
	for i, section := range b.Sections {
		if section.Values == nil {
			if i == 0 {
				return fmt.Errorf("first biome section cannot inherit")
			}
			out.WriteByte(biomeInheritHeader)
			continue
		}
		palette := section.Values.GetUsedPalette()
		if len(palette) == 0 || len(palette) > 65536 {
			return fmt.Errorf("invalid biome palette size")
		}
		width := diskWidth(len(palette))
		header := byte(width << 1)
		if section.Runtime {
			header |= 1
		}
		out.WriteByte(header)
		words, err := packWords(section.Values, width)
		if err != nil {
			return err
		}
		binary.Write(&out, binary.LittleEndian, words)
		if width != 0 {
			binary.Write(&out, binary.LittleEndian, int32(len(palette)))
		}
		binary.Write(&out, binary.LittleEndian, palette)
	}
	if c.Records == nil {
		c.Records = map[string][]byte{}
	}
	c.Records[string([]byte{TagData3D})] = out.Bytes()
	return nil
}
