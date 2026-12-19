# 维护 neomega-celler

本模块负责 Minecraft Bedrock 与 Java 原生存档的读取、编辑与写入，Go 模块路径为 `celler`。面向消费者的 API 与示例见 [README.md](README.md)，格式细节分别见 [bedrock/README.md](bedrock/README.md) 与 [java/README.md](java/README.md)。

## 包职责与单向依赖规则

- `celler`：共享坐标类型 `ChunkPos`、`BlockPos`，不依赖任何子包或外部库。
- `layer_storage`：独立的 16³ 内存层存储（`Palette`、`Plain`、`Map`、`PlaceHolder`），仅依赖标准库，不得依赖 `bedrock`、`java` 或 `storage`。
- `storage`：世界文件后端抽象（`File`、`Writer`、`Directory`、`Pack`），不得依赖 `bedrock` 或 `java`。
- `bedrock/leveldb`：仅封装 `goleveldb` 的 Bedrock 打开参数。
- `bedrock`：管理原生 LevelDB 区块记录、subchunk、生物群系、实体与 `level.dat`，不得依赖 `java`。
- `bedrock/mcworld`：基于 zip 的只读 LevelDB 存储适配，通过 `bedrock.NewReadOnly` 暴露 `*bedrock.World`。
- `java/region`：管理 MCA 槽位、扇区分配、压缩格式与外置 MCC 文件，与 NBT schema 解耦。
- `java`：管理完整区块 NBT、维度目录、实体与 gzip `level.dat`，不得依赖 `bedrock`。

模块只负责原生存档读写与忠实保留，不引入跨版本方块转换规则、邻接修复或渲染逻辑。

## 核心格式不变量

### `layer_storage`

- 层内局部坐标通过 `At(x, y, z)` 对 X/Y/Z 取 `& 15`，确保负数绝对坐标正确回绕。
- 平铺索引顺序固定为 X-Z-Y：`(x << 8) | (z << 4) | y`，即 Y 变化最快；所有实现复用 `posToIndex` 与 `indexToPos`。
- `ConvertPalette` 仅转换 `0..LastPaletteIdx` 已使用条目，且独立复制 `Data` 切片。
- `Map.Same` 必须把未写入键视为 `DefaultValue`，不可仅凭 `len(Data)` 判断均匀性。

### Bedrock LevelDB 与 subchunk

- 区块键格式为小端 `X(4) + Z(4) + [Dimension(4, 仅非零)] + Tag(1) + [SubChunkY(1, 仅 TagSubChunk)]`。`ParseChunkKey` 识别 `0x2b..0x41` 及 `0x76`，非区块记录通过 `World.DB` 保留原样。
- 区块记录写入（`WriteChunk`、`EncodeChunk`）必须复用 `chunkRecordKey` 反解校验后缀，防止误写破坏键空间。
- 方块版本属于调色板条目本身（`bedrock.Block.Version`），禁止挪为 section 统一版本。
- persistent subchunk 支持版本 1、8、9；版本 9 额外校验载荷内 Y 与数据库键 Y 一致。
- 实体索引键为 `digp` + `ChunkPrefix`，每 8 字节对应一条 `actorprefix` 记录；写入实体必须通过 `leveldb.Batch` 原子提交，并检查 `readOnly`。
- `Data3D` 首个生物群系 section 的 Y 由维度高度定义决定，记录本身不携带它；`0xff` 表示沿用上一 section，且首项不可沿用。

### Java Anvil 与 NBT

- 保留未修改的区块记录与未知 NBT 字段，不得为方便读取而重建整份区块文档。
- 若存在 `Level` 复合标签则按旧版布局（`Sections`、`TileEntities`、`Palette`/`BlockStates`）读写；`DataVersion < 2529` 时调色板索引为可跨 long 的连续位流，`>= 2529` 时每个索引独占同一 long 内的位段，剩余位留空。
- 旧版单一调色板仍写出完整索引数组；现代 `block_states` 单一调色板省略 `data`。
- 1.13 之前的数字 ID（`Blocks`/`Data`/`Add`）读取 section 时明确报错，不得以默认空气掩盖。
- Java 生物群系固定为 4×4×4（64 项）数组，顺序为 Y-Z-X。
- 独立实体记录（`entities` 目录）存在时优先于地形区块中的 `Level.Entities`。

## 所有权与持久化约束

- 不存在的区块或 section 返回 `fs.ErrNotExist`；全空气层是有效数据。
- Java `World` 借用文件后端，关闭顺序必须为先 `world.Close()`、再关闭 `PackFS`。
- `World.Commit()` 必须先 `Flush` 所有 region，再提交后端。创建 PackFS 快照前须先 `Flush`；恢复快照前关闭句柄，恢复后重新打开。
- 同一个 `World` 及其文件后端由单个 goroutine 使用；并行计算仅处理独占数据。

## 强制验证命令

每次修改完成后在仓库根目录执行：

```sh
GOWORK=off go test -count=1 -race ./...
GOWORK=off go vet ./...
```

修改编解码或持久化逻辑时，须在对应测试中验证未知字段保留、负坐标、多层与条目版本、MCC 内外切换以及重读一致性。示例修改后检查 `examples/inspect-bedrock` 与 `examples/inspect-java` 的中文注释与句柄关闭顺序。
