package java

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"celler"
	"celler/layer_storage"
	"neomega-blocks/ir"
	nbt "neomega-nbt/presets/v1"
)

func testPaletteWords(indices []int, width int, dense bool) []int64 {
	// 逐位写入作为独立参照，避免测试与被测实现共用跨 long 的移位算法。
	count := (len(indices) + (64 / width) - 1) / (64 / width)
	if dense {
		count = (len(indices)*width + 63) / 64
	}
	words := make([]int64, count)
	for i, index := range indices {
		offset := (i/(64/width))*64 + (i%(64/width))*width
		if dense {
			offset = i * width
		}
		for bit := 0; bit < width; bit++ {
			if index&(1<<bit) != 0 {
				words[(offset+bit)/64] |= int64(uint64(1) << ((offset + bit) % 64))
			}
		}
	}
	return words
}

func TestJavaPalettePackingVersions(t *testing.T) {
	// 同一坐标序列覆盖切换点两侧，既验证读取，也独立核对写回的磁盘位布局。
	for _, version := range []int32{1976, 2528, 2529, 2730, 4189} {
		for _, width := range []int{5, 6, 7} {
			t.Run(fmt.Sprintf("version_%d_bits_%d", version, width), func(t *testing.T) {
				legacy, dense := version < 2844, version < 2529
				size := (1 << (width - 1)) + 1
				entries := make([]nbt.Compound, size)
				for i := range entries {
					entries[i] = nbt.Compound{"Name": fmt.Sprintf("example:block_%d", i), "custom": int16(i)}
				}
				indices := make([]int, 4096)
				for i := range indices {
					indices[i] = (i*13 + 7) % size
				}
				words := testPaletteWords(indices, width, dense)
				section := nbt.Compound{"Y": int8(3), "SkyLight": nbt.Array([]byte{1, 2}), "custom": "section"}
				terrain := nbt.Compound{"xPos": int32(-2), "zPos": int32(3), "custom": "terrain"}
				root := nbt.Compound{"DataVersion": version, "custom": "root"}
				sectionsKey := "sections"
				if legacy {
					section["Palette"], section["BlockStates"] = entries, nbt.Array(words)
					sectionsKey = "Sections"
					root["Level"] = terrain
				} else {
					section["block_states"] = nbt.Compound{"palette": entries, "data": nbt.Array(words)}
					terrain = root
					terrain["xPos"], terrain["zPos"] = int32(-2), int32(3)
				}
				terrain[sectionsKey] = []nbt.Compound{section, {"Y": int8(4), "BlockLight": nbt.Array([]byte{5})}}
				original := nbt.Document{Name: "test", Value: root}
				raw, err := nbt.EncodeDocument(original, nbt.EncodingBigEndian)
				if err != nil {
					t.Fatal(err)
				}
				chunk, err := DecodeChunk(raw, nil)
				if err != nil {
					t.Fatal(err)
				}
				pos, err := chunk.Position()
				if err != nil || pos != (celler.ChunkPos{X: -2, Z: 3}) {
					t.Fatal(pos, err)
				}
				decoded, err := chunk.Section(3)
				if err != nil {
					t.Fatal(err)
				}
				for i, want := range indices {
					at := layer_storage.At(i&15, i>>8, i>>4&15)
					if got := decoded.Blocks.GetIndex(at); got != want {
						t.Fatalf("cell %d: %d != %d", i, got, want)
					}
					if got := decoded.Blocks.Get(at); got != ir.IRBlock(fmt.Sprintf("example:block_%d []", want)) {
						t.Fatal(i, got)
					}
				}
				if !reflect.DeepEqual(chunk.NBT, original) {
					t.Fatal("读取改变原始 NBT")
				}
				light, err := chunk.Section(4)
				if err != nil || light.Blocks != nil {
					t.Fatal(light, err)
				}
				for _, i := range []int{64 / width, 4095} {
					indices[i] = size - 1
					decoded.Blocks.SetIndex(layer_storage.At(i&15, i>>8, i>>4&15), size-1)
				}
				if err = chunk.SetSection(decoded); err != nil {
					t.Fatal(err)
				}
				encoded, err := chunk.Encode()
				if err != nil {
					t.Fatal(err)
				}
				back, err := DecodeChunk(encoded, nil)
				if err != nil {
					t.Fatal(err)
				}
				after, err := back.Section(3)
				if err != nil {
					t.Fatal(err)
				}
				for i, want := range indices {
					if got := after.Blocks.GetIndex(layer_storage.At(i&15, i>>8, i>>4&15)); got != want {
						t.Fatalf("written cell %d: %d != %d", i, got, want)
					}
				}
				data := after.NBT["BlockStates"]
				if !legacy {
					data = after.NBT["block_states"].(nbt.Compound)["data"]
				}
				gotWords, ok := nbt.ArrayValues[int64](data)
				if !ok || !reflect.DeepEqual(gotWords, testPaletteWords(indices, width, dense)) {
					t.Fatal("写回的位布局不正确")
				}
				if !reflect.DeepEqual(after.entries, entries) || after.NBT["custom"] != "section" || back.NBT.Name != "test" || back.NBT.Value["custom"] != "root" {
					t.Fatal("未知字段丢失")
				}
				if legacy {
					if _, exists := back.NBT.Value["sections"]; exists {
						t.Fatal("旧区块写入了现代字段")
					}
					if _, exists := after.NBT["block_states"]; exists {
						t.Fatal("旧 section 写入了现代字段")
					}
					if back.NBT.Value["Level"].(nbt.Compound)["custom"] != "terrain" {
						t.Fatal("Level 未知字段丢失")
					}
				}
				if err = back.DeleteSection(3); err != nil {
					t.Fatal(err)
				}
				if _, err = back.Section(3); !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
				ys, err := back.SectionYs()
				if err != nil || !reflect.DeepEqual(ys, []int32{4}) {
					t.Fatal(ys, err)
				}
				if err = back.SetSection(decoded); err != nil {
					t.Fatal(err)
				}
				if _, err = back.Section(3); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestLegacySinglePaletteAndInvalidData(t *testing.T) {
	// 旧版均匀层仍保留 BlockStates；损坏位数组和数字 ID 格式必须明确失败。
	for _, version := range []int32{1976, 2529} {
		chunk := &Chunk{NBT: nbt.Document{Value: nbt.Compound{"DataVersion": version, "Level": nbt.Compound{"xPos": int32(0), "zPos": int32(0)}}}}
		uniform := &Section{Y: 0, Blocks: layer_storage.MakePaletteStorage(ir.IRBlock("minecraft:stone []"))}
		if err := chunk.SetSection(uniform); err != nil {
			t.Fatal(err)
		}
		section, err := chunk.Section(0)
		if err != nil || section.Blocks.Get(layer_storage.At(15, 15, 15)) != "minecraft:stone []" {
			t.Fatal(section, err)
		}
		words, ok := nbt.ArrayValues[int64](section.NBT["BlockStates"])
		if !ok || len(words) != 256 {
			t.Fatal("均匀旧层没有写出完整索引")
		}
		sections := chunk.NBT.Value["Level"].(nbt.Compound)["Sections"].([]nbt.Compound)
		sections[0]["Palette"] = []nbt.Compound{{"Name": "minecraft:air"}, {"Name": "minecraft:stone"}}
		sections[0]["BlockStates"] = nbt.Array([]int64{0})
		if _, err = chunk.Section(0); err == nil || !strings.Contains(err.Error(), "length") {
			t.Fatal(err)
		}
		words[0] = 3
		sections[0]["BlockStates"] = nbt.Array(words)
		if _, err = chunk.Section(0); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"Blocks", "Data", "Add"} {
		chunk := &Chunk{NBT: nbt.Document{Value: nbt.Compound{"DataVersion": int32(1343), "Level": nbt.Compound{"Sections": []nbt.Compound{{"Y": int8(0), key: nbt.Array([]byte{1})}}}}}}
		if _, err := chunk.Section(0); err == nil || !strings.Contains(err.Error(), "数字 ID") {
			t.Fatal(key, err)
		}
	}
}

func TestLegacyBlockAndChunkEntities(t *testing.T) {
	// 方块实体沿用绝对坐标检查，普通实体沿用旧版 Level.Entities，并在实际 region 中重读。
	level := nbt.Compound{
		"xPos": int32(-2), "zPos": int32(3), "Sections": []nbt.Compound{},
		"TileEntities": []nbt.Compound{
			{"id": "minecraft:chest", "x": int32(-17), "y": int32(50), "z": int32(48), "custom": "keep"},
			{"id": "minecraft:chest", "x": int32(0), "y": int32(50), "z": int32(48)},
		},
		"Entities": []nbt.Compound{{"id": "minecraft:armor_stand", "custom": "keep"}},
	}
	chunk := &Chunk{NBT: nbt.Document{Value: nbt.Compound{"DataVersion": int32(1976), "Level": level}}}
	entities, issues, err := chunk.BlockEntities()
	if err != nil || len(entities) != 1 || len(issues) != 1 || entities[0].Pos != (celler.BlockPos{X: -17, Y: 50, Z: 48}) || entities[0].NBT["custom"] != "keep" {
		t.Fatal(entities, issues, err)
	}
	path := t.TempDir()
	world, err := OpenDirectory(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = world.WriteChunk(Overworld, chunk); err != nil {
		t.Fatal(err)
	}
	if err = world.Close(); err != nil {
		t.Fatal(err)
	}
	world, err = OpenDirectory(path, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer world.Close()
	got, err := world.ReadChunkEntities(Overworld, celler.ChunkPos{X: -2, Z: 3})
	if err != nil || !reflect.DeepEqual(got, level["Entities"]) {
		t.Fatal(got, err)
	}
	back, err := world.ReadChunk(Overworld, celler.ChunkPos{X: -2, Z: 3})
	if err != nil || !reflect.DeepEqual(back.NBT, chunk.NBT) {
		t.Fatal(back, err)
	}
}
