package java

import (
	"fmt"
	"io/fs"
	"maps"
	"math/bits"
	"strconv"

	"celler"
	"celler/layer_storage"
	"neomega-blocks/blockconv"
	"neomega-blocks/ir"
	encoder_go "neomega-nbt/encoder-go-object"
	nbt "neomega-nbt/presets/v1"
)

const (
	// 20w17a（DataVersion 2529）起调色板索引不再跨 64 位 long 边界。
	dataVersionNonSpanning = 2529
	sectionBlockCount      = 4096
	sectionBiomeCount      = 64
)

// Chunk 保留完整的根 NBT 文档。对 section 的修改须通过 SetSection 显式写回；
// 其余字段保留原有名称与 NBT 类型。
type Chunk struct {
	NBT                nbt.Document
	LegacyJavaBlockCvt blockconv.Schema
}

type chunkLayout struct {
	// 字段布局取自原文档，编辑旧存档时仍写回 Level，避免混入新版字段。
	data             nbt.Compound
	sectionsKey      string
	blockEntitiesKey string
	legacy           bool
	dense            bool
}

func (c *Chunk) layout() (chunkLayout, error) {
	// 20w17a（2529）开始每个索引独占一个 long 内的位段；Level 包裹直到 1.18 才移除。
	if raw, exists := c.NBT.Value["Level"]; exists {
		level, ok := raw.(nbt.Compound)
		if !ok {
			return chunkLayout{}, fmt.Errorf("Java chunk Level must be a compound")
		}
		version, _ := c.NBT.Value["DataVersion"].(int32)
		return chunkLayout{
			data:             level,
			sectionsKey:      "Sections",
			blockEntitiesKey: "TileEntities",
			legacy:           true,
			dense:            version < dataVersionNonSpanning,
		}, nil
	}
	if _, exists := c.NBT.Value["Sections"]; exists {
		return chunkLayout{}, fmt.Errorf("unsupported Java section layout: Sections without Level")
	}
	return chunkLayout{data: c.NBT.Value, sectionsKey: "sections", blockEntitiesKey: "block_entities"}, nil
}

func DecodeChunk(data []byte, legacyJavaBlockCvt blockconv.Schema) (*Chunk, error) {
	doc, err := nbt.DecodeDocument(data, nbt.EncodingBigEndian)
	if err != nil {
		return nil, err
	}
	return &Chunk{NBT: doc, LegacyJavaBlockCvt: legacyJavaBlockCvt}, nil
}
func (c *Chunk) Encode() ([]byte, error) { return nbt.EncodeDocument(c.NBT, nbt.EncodingBigEndian) }

// NewChunk initializes a chunk document with explicit format version. World
// generation fields and section contents are supplied by the caller.
func NewChunk(pos celler.ChunkPos, dataVersion int32) *Chunk {
	return &Chunk{NBT: nbt.Document{Value: nbt.Compound{
		"xPos": pos.X, "zPos": pos.Z, "DataVersion": dataVersion, "sections": []nbt.Compound{},
	}}}
}
func (c *Chunk) Position() (celler.ChunkPos, error) {
	layout, err := c.layout()
	if err != nil {
		return celler.ChunkPos{}, err
	}
	x, xOK := layout.data["xPos"].(int32)
	z, zOK := layout.data["zPos"].(int32)
	if !xOK || !zOK {
		return celler.ChunkPos{}, fmt.Errorf("chunk requires Int xPos and zPos")
	}
	return celler.ChunkPos{X: x, Z: z}, nil
}

type BlockEntity struct {
	// 保留绝对坐标和原始 NBT，调用方可按自己的 section 或实体类型组织数据。
	Pos celler.BlockPos
	NBT nbt.Compound
}

type BlockEntityIssue struct {
	// 单项错误不阻止读取同一区块中的其他实体，Index 对应原列表下标。
	Index int
	Err   error
}

func (c *Chunk) BlockEntities() ([]BlockEntity, []BlockEntityIssue, error) {
	// 列表损坏与单项坐标损坏分开返回，便于消费者保留可用的实体。
	layout, err := c.layout()
	if err != nil {
		return nil, nil, err
	}
	value, exists := layout.data[layout.blockEntitiesKey]
	if !exists {
		return nil, nil, nil
	}
	values, ok := nbt.Compounds(value)
	if !ok {
		return nil, nil, fmt.Errorf("%s must be a compound list (%T)", layout.blockEntitiesKey, value)
	}
	if len(values) == 0 {
		return nil, nil, nil
	}
	chunk, err := c.Position()
	if err != nil {
		return nil, nil, err
	}
	var entities []BlockEntity
	var issues []BlockEntityIssue
	for index, value := range values {
		x, xOK := value["x"].(int32)
		y, yOK := value["y"].(int32)
		z, zOK := value["z"].(int32)
		pos := celler.BlockPos{X: x, Y: y, Z: z}
		if !xOK || !yOK || !zOK || pos.Chunk() != chunk {
			issues = append(issues, BlockEntityIssue{
				Index: index,
				Err:   fmt.Errorf("block entity requires Int x/y/z inside its chunk"),
			})
			continue
		}
		entities = append(entities, BlockEntity{Pos: pos, NBT: value})
	}
	return entities, issues, nil
}

// Section contains one block palette and 4×4×4 biome samples in Y-Z-X order.
// Nil Blocks or Biomes means that field is absent, e.g. a light-only section.
// NBT retains the section's other fields, including light arrays.
type Section struct {
	Y       int32
	Blocks  *layer_storage.Palette[ir.IRBlock]
	Biomes  *[64]string
	NBT     nbt.Compound
	entries []nbt.Compound
	states  []ir.IRBlock
	// 现代条目省略的属性来自调用方提供的 Java 属性域；写回仍使用 id/properties。
	modernPalette bool
}

func (layout chunkLayout) sections() ([]nbt.Compound, error) {
	// 缺少列表表示尚无 section；已有但格式错误的列表不能当成空区块。
	value, exists := layout.data[layout.sectionsKey]
	if !exists {
		return nil, nil
	}
	sections, ok := nbt.Compounds(value)
	if !ok {
		return nil, fmt.Errorf("%s must be a compound list", layout.sectionsKey)
	}
	return sections, nil
}

func (c *Chunk) Section(y int32) (*Section, error) {
	layout, err := c.layout()
	if err != nil {
		return nil, err
	}
	sections, err := layout.sections()
	if err != nil {
		return nil, err
	}
	for _, value := range sections {
		sy, ok := value["Y"].(int8)
		if !ok {
			return nil, fmt.Errorf("section requires Byte Y")
		}
		if int32(sy) == y {
			section, err := decodeSection(value, layout, c.LegacyJavaBlockCvt)
			if err != nil {
				return nil, fmt.Errorf("Java section Y=%d: %w", y, err)
			}
			return section, nil
		}
	}
	return nil, fs.ErrNotExist
}
func (c *Chunk) SectionYs() ([]int32, error) {
	layout, err := c.layout()
	if err != nil {
		return nil, err
	}
	sections, err := layout.sections()
	if err != nil {
		return nil, err
	}
	ys := make([]int32, 0, len(sections))
	for _, section := range sections {
		y, ok := section["Y"].(int8)
		if !ok {
			return nil, fmt.Errorf("section requires Byte Y")
		}
		ys = append(ys, int32(y))
	}
	return ys, nil
}
func (c *Chunk) SetSection(section *Section) error {
	layout, err := c.layout()
	if err != nil {
		return err
	}
	value, err := section.encode(layout)
	if err != nil {
		return err
	}
	sections, err := layout.sections()
	if err != nil {
		return err
	}
	next := append([]nbt.Compound(nil), sections...)
	for i, s := range next {
		if y, ok := s["Y"].(int8); ok && int32(y) == section.Y {
			next[i] = value
			layout.data[layout.sectionsKey] = next
			return nil
		}
	}
	layout.data[layout.sectionsKey] = append(next, value)
	return nil
}
func (c *Chunk) DeleteSection(y int32) error {
	layout, err := c.layout()
	if err != nil {
		return err
	}
	sections, err := layout.sections()
	if err != nil {
		return err
	}
	next := make([]nbt.Compound, 0, len(sections))
	for _, s := range sections {
		sy, ok := s["Y"].(int8)
		if !ok {
			return fmt.Errorf("section requires Byte Y")
		}
		if int32(sy) != y {
			next = append(next, s)
		}
	}
	layout.data[layout.sectionsKey] = next
	return nil
}

func decodeSection(value nbt.Compound, layout chunkLayout, legacyJavaBlockCvt blockconv.Schema) (*Section, error) {
	// 将存档调色板还原成完整方块状态，同时保留原条目供未修改状态写回。
	y, ok := value["Y"].(int8)
	if !ok {
		return nil, fmt.Errorf("section requires Byte Y")
	}
	s := &Section{Y: int32(y), NBT: maps.Clone(value)}
	for _, key := range []string{"Blocks", "Data", "Add"} {
		if _, exists := value[key]; exists {
			return nil, fmt.Errorf("不支持 Java 1.13 之前的数字 ID 方块格式（%s）；请先用 Minecraft 升级存档", key)
		}
	}
	states, paletteKey, dataKey := value, "Palette", "BlockStates"
	_, hasPalette := value[paletteKey]
	_, hasData := value[dataKey]
	hasBlocks := hasPalette || hasData
	if !layout.legacy {
		paletteKey, dataKey = "palette", "data"
		if raw, exists := value["block_states"]; exists {
			var ok bool
			states, ok = raw.(nbt.Compound)
			if !ok {
				return nil, fmt.Errorf("block_states must be a compound")
			}
			hasBlocks = true
		}
	}
	if hasBlocks {
		entries, ok := nbt.Compounds(states[paletteKey])
		if names, compact := states[paletteKey].([]string); compact {
			entries = make([]nbt.Compound, len(names))
			for i, name := range names {
				// NBT 混合列表用空键 compound 包装字符串，统一保留这种磁盘形状。
				entries[i] = nbt.Compound{"": name}
			}
			ok = true
		}
		if !ok || len(entries) == 0 || len(entries) > sectionBlockCount {
			return nil, fmt.Errorf("invalid block palette")
		}
		palette := make([]ir.IRBlock, len(entries))
		for i, entry := range entries {
			nameKey, propertiesKey := "Name", "Properties"
			_, legacy := entry[nameKey]
			if !legacy {
				nameKey, propertiesKey = "id", "properties"
				if _, wrapped := entry[""]; wrapped {
					nameKey = ""
				}
				s.modernPalette = true
			}
			name, ok := entry[nameKey].(string)
			if !ok {
				return nil, fmt.Errorf("palette entry %d requires string %q", i, nameKey)
			}
			props := map[string]any{}
			if raw, exists := entry[propertiesKey]; exists {
				var ok bool
				props, ok = raw.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("%s must be a compound", propertiesKey)
				}
				for key, value := range props {
					if _, ok := value.(string); !ok {
						return nil, fmt.Errorf("Java property %s must be a string", key)
					}
				}
				props = maps.Clone(props)
			}
			if !legacy {
				// 只用调用方提供的默认值补齐缺失属性，保留存档中的显式值。
				defaults, _ := legacyJavaBlockCvt.BlockProperties(name)
				for key, property := range defaults {
					if _, exists := props[key]; !exists {
						value, err := strconv.Unquote(property.Default)
						if err != nil {
							return nil, err
						}
						props[key] = value
					}
				}
			}
			block, err := ir.NewIRBlockFromGo(name, props)
			if err != nil {
				return nil, err
			}
			palette[i] = block
		}
		indices, err := unpack(states[dataKey], len(entries), sectionBlockCount, 4, layout.dense)
		if err != nil {
			return nil, err
		}
		s.Blocks = layer_storage.MakePaletteStorage(palette[0])
		s.Blocks.Fill(bits.Len(uint(len(palette)-1)), palette[0])
		s.Blocks.SetPalette(palette)
		for i, index := range indices {
			s.Blocks.SetIndex(layer_storage.At(i&15, i>>8, i>>4&15), index)
		}
		s.entries = entries
		s.states = palette
	}
	if raw, exists := value["biomes"]; exists {
		biomes, ok := raw.(nbt.Compound)
		if !ok {
			return nil, fmt.Errorf("biomes must be a compound")
		}
		palette, ok := biomes["palette"].([]string)
		if !ok || len(palette) == 0 || len(palette) > sectionBiomeCount {
			return nil, fmt.Errorf("invalid biome palette")
		}
		indices, err := unpack(biomes["data"], len(palette), sectionBiomeCount, 1, false)
		if err != nil {
			return nil, err
		}
		s.Biomes = new([sectionBiomeCount]string)
		for i, index := range indices {
			s.Biomes[i] = palette[index]
		}
	}
	return s, nil
}

func (s *Section) encode(layout chunkLayout) (nbt.Compound, error) {
	// 将编辑后的层写回原 NBT，沿用来源调色板的字段命名和未改动条目。
	if s.Y < -128 || s.Y > 127 {
		return nil, fmt.Errorf("section Y outside Byte range: %d", s.Y)
	}
	value := maps.Clone(s.NBT)
	if value == nil {
		value = nbt.Compound{}
	}
	value["Y"] = int8(s.Y)
	if s.Blocks == nil {
		if layout.legacy {
			delete(value, "Palette")
			delete(value, "BlockStates")
		} else {
			delete(value, "block_states")
		}
	} else {
		palette := s.Blocks.GetUsedPalette()
		entries := make([]nbt.Compound, len(palette))
		for i, block := range palette {
			if !block.IsTidy() {
				return nil, fmt.Errorf("palette entry %d must be tidy IR", i)
			}
			if i < len(s.states) && block == s.states[i] {
				entries[i] = s.entries[i]
				continue
			}
			var props map[string]any
			if err := block.States().CastToString().DecodeToHL(encoder_go.NewGoObjEncoder(&props, encoder_go.EncodeOption{})); err != nil {
				return nil, err
			}
			nameKey, propertiesKey := "Name", "Properties"
			if s.modernPalette {
				nameKey, propertiesKey = "id", "properties"
			}
			entries[i] = nbt.Compound{nameKey: block.NameWithNameSpace()}
			if len(props) > 0 {
				entries[i][propertiesKey] = props
			}
		}
		states, paletteKey, dataKey := value, "Palette", "BlockStates"
		if !layout.legacy {
			states, _ = value["block_states"].(nbt.Compound)
			states = maps.Clone(states)
			if states == nil {
				states = nbt.Compound{}
			}
			paletteKey, dataKey = "palette", "data"
		}
		states[paletteKey] = entries
		// 全部仍为字符串时保留紧凑列表；混合条目已经是合法的 compound 列表。
		if s.modernPalette {
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				name, wrapped := entry[""].(string)
				if !wrapped {
					break
				}
				names = append(names, name)
			}
			if len(names) == len(entries) {
				states[paletteKey] = names
			}
		}
		indices := make([]int, 4096)
		for i := range indices {
			indices[i] = s.Blocks.GetIndex(layer_storage.At(i&15, i>>8, i>>4&15))
		}
		words, err := pack(indices, len(palette), 4, layout.dense)
		if err != nil {
			return nil, err
		}
		// 旧版单一调色板仍写满 4096 个索引；现代单一调色板才省略 data。
		if len(palette) == 1 && !layout.legacy {
			delete(states, dataKey)
		} else {
			states[dataKey] = nbt.Array(words)
		}
		if !layout.legacy {
			value["block_states"] = states
		}
	}
	if s.Biomes == nil {
		delete(value, "biomes")
	} else {
		palette := []string{}
		lookup := map[string]int{}
		indices := make([]int, 64)
		for i, name := range s.Biomes {
			index, ok := lookup[name]
			if !ok {
				index = len(palette)
				lookup[name] = index
				palette = append(palette, name)
			}
			indices[i] = index
		}
		biomes, _ := value["biomes"].(nbt.Compound)
		biomes = maps.Clone(biomes)
		if biomes == nil {
			biomes = nbt.Compound{}
		}
		biomes["palette"] = palette
		words, err := pack(indices, len(palette), 1, false)
		if err != nil {
			return nil, err
		}
		if len(palette) == 1 {
			delete(biomes, "data")
		} else {
			biomes["data"] = nbt.Array(words)
		}
		value["biomes"] = biomes
	}
	return value, nil
}

func packedWordCount(count, width int, dense bool) (wordCount, perWord int) {
	perWord = 64 / width
	if dense {
		return (count*width + 63) / 64, perWord
	}
	return (count + perWord - 1) / perWord, perWord
}

func bitOffset(i, width, perWord int, dense bool) (word, shift int) {
	if dense {
		return i * width / 64, i * width % 64
	}
	return i / perWord, (i % perWord) * width
}

// unpack 按区块打包规则解包 64 位 long 数组中的调色板索引。
// 连续位流（dense）允许索引横跨相邻 long；补齐格式跳过每个 long 的尾部空位。
func unpack(data any, paletteSize, count, minBits int, dense bool) ([]int, error) {
	out := make([]int, count)
	if paletteSize == 1 {
		return out, nil
	}
	width := max(minBits, bits.Len(uint(paletteSize-1)))
	wordCount, perWord := packedWordCount(count, width, dense)
	words, ok := nbt.ArrayValues[int64](data)
	if !ok || len(words) != wordCount {
		return nil, fmt.Errorf("invalid palette data length")
	}
	mask := uint64(1<<width) - 1
	for i := range out {
		word, shift := bitOffset(i, width, perWord, dense)
		value := uint64(words[word]) >> shift
		if dense && shift+width > 64 {
			value |= uint64(words[word+1]) << (64 - shift)
		}
		out[i] = int(value & mask)
		if out[i] >= paletteSize {
			return nil, fmt.Errorf("palette index out of range at %d", i)
		}
	}
	return out, nil
}

// pack 按目标区块的打包规则写回索引数组，旧版编辑不会悄悄切换为新版位布局。
func pack(indices []int, paletteSize, minBits int, dense bool) ([]int64, error) {
	if paletteSize < 1 {
		return nil, fmt.Errorf("empty palette")
	}
	width := max(minBits, bits.Len(uint(paletteSize-1)))
	wordCount, perWord := packedWordCount(len(indices), width, dense)
	words := make([]int64, wordCount)
	for i, index := range indices {
		if index < 0 || index >= paletteSize {
			return nil, fmt.Errorf("palette index out of range at %d", i)
		}
		word, shift := bitOffset(i, width, perWord, dense)
		words[word] |= int64(uint64(index) << shift)
		if dense && shift+width > 64 {
			words[word+1] |= int64(uint64(index) >> (64 - shift))
		}
	}
	return words, nil
}
