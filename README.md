# neomega-celler

`neomega-celler` 提供 Minecraft Bedrock 与 Java 原生存档的读取、编辑与写入能力。Go 模块名为 `celler`，导入路径使用 `celler/...`。

存档先以原始记录或完整 NBT 文档读入，仅在调用方请求某个 16×16×16 section 时才解码方块与生物群系。这种按需解析的方式保留了尚未解释的记录与字段，也允许直接操作底层原始字节。

模块结构约束、不变量与验证要求见 [AGENTS.md](AGENTS.md)。各版本存档的细节分别见 [bedrock/README.md](bedrock/README.md) 与 [java/README.md](java/README.md)。

## 包入口一览

| 包 | 主要入口 | 职责 |
| :--- | :--- | :--- |
| `celler` | `ChunkPos`、`BlockPos` | 共享的区块坐标与绝对方块坐标 |
| `layer_storage` | `New`、`MakePaletteStorage`、`Palette`、`Plain`、`Map`、`PlaceHolder`、`ConvertPalette` | 独立的 16³ 内存层存储及实现间复制，坐标顺序为 X-Z-Y |
| `storage` | `File`、`Writer`、`WriteFile`、`OpenDirectory`、`Directory`、`Pack` | 世界文件后端接口、本机目录与 `neomega-packfs` 适配 |
| `bedrock` | `Open`、`NewReadOnly`、`World`、`Chunk`、`Section`、`RuntimeSection`、`NetworkSection`、`Actor`、`EncodeChunk` | Bedrock 原生区块记录、多层 subchunk、生物群系、实体与 `level.dat` |
| `bedrock/leveldb` | `Open` | 以 Bedrock 压缩选项打开本机 LevelDB 数据库 |
| `bedrock/mcworld` | `Open`、`World` | 只读打开 zip 封装的 `.mcworld`，通过 `Bedrock()` 暴露 `*bedrock.World` |
| `java` | `Open`、`OpenDirectory`、`World`、`Chunk`、`Section`、`Dimension`、`RegionKind`、`NewChunk` | Java 完整区块 NBT、维度目录、实体与 gzip `level.dat` |
| `java/region` | `Open`、`Region`、`Record`、`Compress`、`Name`、`ParseName` | MCA 槽位、扇区分配、压缩记录与外置 MCC 文件 |

基础依赖为 `neomega-nbt/presets/v1`（NBT 文档编解码）、`neomega-blocks/ir`（规范化方块状态文本表示）、`neomega-blocks/blockconv`（Java 省略属性补齐）与 `neomega-packfs`（容器、原子提交与快照）。

## 后端与版本编解码如何组合

两条主链路彼此独立，均复用 `celler` 坐标与 `layer_storage` 内存层容器：

- Bedrock：`bedrock.Open` 打开本机目录与 `bedrock/leveldb`，按记录读写 `bedrock.Chunk`，按需解码为 `bedrock.Section`（每个 section 含多个 `Palette[bedrock.Block]` 层）。`.mcworld` 压缩包经 `bedrock/mcworld.Open` 挂载为只读 `*bedrock.World`。
- Java：`java.Open` 接收任意 `fs.FS`（只读）或 `storage.Writer`（可写，如 `storage.Directory` 或 `storage.Pack`），通过 `java/region` 管理 MCA/MCC 文件，读写完整 `java.Chunk` 文档，并按需解码为 `java.Section`（含单个 `Palette[ir.IRBlock]` 层与 4³ 生物群系数组）。

## 内存层存储（`layer_storage`）

层内坐标使用 `layer_storage.Position`。`layer_storage.At(x, y, z)` 取坐标的低四位，同样适用于负数绝对坐标。平铺下标固定为 `(x << 8) | (z << 4) | y`，即 Y 变化最快；各版本编解码器负责磁盘布局与该内存布局之间的转换。

- `Palette`：重复值较多时，以局部调色板与压缩索引减少内存，支持 `ConvertPalette` 生成独立的新调色板与索引切片。
- `Plain`：平铺保存 4096 个值，适合连续扫描运算。
- `Map`：仅保存非默认位置，适合高度稀疏的层。
- `PlaceHolder`：用单个值表示均匀层，`Set` 为空操作，`CopyFrom` 仅复制源默认值。

所有实现均支持 `CopyFrom`。`ConvertPalette` 只转换已使用区间（`0..LastPaletteIdx`）内的调色板条目，并深拷贝压缩索引数组，修改结果不会影响源对象。

## 快速示例

### 读取并修改 Bedrock section

```go
world, err := bedrock.Open(directory, bedrock.Options{})
if err != nil {
	return err
}
defer world.Close()

chunk, err := world.ReadChunk(0, celler.ChunkPos{X: -2, Z: 3})
if err != nil {
	return err
}
section, err := chunk.Section(-4)
if err != nil {
	return err
}
// block 的 State（须为 tidy IR）与 Version 由调用方按来源版本提供。
section.Layers[0].Blocks.Set(layer_storage.At(1, 2, 3), block)
if err := chunk.SetSection(section); err != nil {
	return err
}
return world.WriteChunk(chunk, &opt.WriteOptions{Sync: true})
```

`opt` 来自 `github.com/df-mc/goleveldb/leveldb/opt`。传入 `nil` 使用 LevelDB 默认写入策略。

### 读取并修改 Java section（支持目录与 PackFS）

```go
world, err := java.Open(
	storage.Pack{PackFS: container},
	java.Options{MaxOpenRegions: 16},
)
if err != nil {
	return err
}
defer world.Close()

chunk, err := world.ReadChunk(java.Overworld, celler.ChunkPos{X: -2, Z: 3})
if err != nil {
	return err
}
section, err := chunk.Section(-4)
if err != nil {
	return err
}
section.Blocks.Set(layer_storage.At(1, 2, 3), ir.IRBlock("minecraft:stone []"))
if err := chunk.SetSection(section); err != nil {
	return err
}
if err := world.WriteChunk(java.Overworld, chunk); err != nil {
	return err
}
return world.Commit()
```

写入持久化分两步：`Flush` 将全部 region 头表与数据写入后端；`Commit` 先 `Flush`，再调用后端提交。关闭容器前必须先关闭 `world`。

## 错误与所有权约定

- 不存在的区块或 section 返回 `fs.ErrNotExist`；全空气层属于有效数据。
- 损坏记录与不支持的编码直接返回错误，不以默认空气掩盖解码失败。
- `World` 及其文件后端须在同一个 goroutine 内使用。计算任务可接收独占区块并行执行 `bedrock.EncodeChunk`、`java.DecodeChunk`、`java.DecodeEntities` 或 `region.Compress`，再由世界句柄所有者统一写入。
- 读取后返回的切片由调用方持有；修改提取出的 section 后，必须通过 `SetSection` 显式写回所属区块。

## 运行测试与示例

本地开发使用 Go 1.25.5，并与 `neomega-blocks`、`neomega-nbt`、`neomega-packfs` 保持同级目录。

```sh
GOWORK=off go test -count=1 -race ./...
GOWORK=off go vet ./...
```

只读检查示例位于 `examples/inspect-bedrock` 与 `examples/inspect-java`：

```sh
GOWORK=off go run ./examples/inspect-bedrock -world /path/to/bedrock-world -dimension 0 -x -2 -z 3
GOWORK=off go run ./examples/inspect-java -world /path/to/java-world -dimension . -x -2 -z 3
GOWORK=off go run ./examples/inspect-java -pack /path/to/world.pack -dimension DIM-1 -x -2 -z 3
```
