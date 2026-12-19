# Java Anvil 存档与 region 指南

`celler/java` 与 `celler/java/region` 负责 Java 版原生存档的读写，支持本机目录（`storage.Directory` / `os.DirFS`）与 `neomega-packfs`（`storage.Pack`）。

## 维度与 MCA 容器

- 维度以世界根目录下的相对路径表示：主世界 `java.Overworld`（`.`）、下界 `java.Nether`（`DIM-1`）、末地 `java.End`（`DIM1`），自定义维度使用 `java.Dimension("dimensions/namespace/name")`。
- `RegionKind` 选择子目录：`Terrain`（`region`）、`Entities`（`entities`）与 `POI`（`poi`）。
- 每个 `r.<rx>.<rz>.mca` 管理 32×32 个区块槽位（`rx = cx >> 5`，`rz = cz >> 5`），头部固定 2 个 4096 字节扇区（1024 个位置项 + 1024 个时间戳项）。
- `java/region` 读取 gzip（1）、zlib（2）、未压缩（3）及 Java LZ4Block 分帧流（4）；普通写入使用 zlib。载荷超过 255 个扇区时写入外置 `c.<cx>.<cz>.mcc` 文件，并通过临时文件重命名替换以避免截断旧文件。
- `World` 默认缓存最多 16 个打开的 region 文件（可通过 `Options.MaxOpenRegions` 调整）。

## 区块 NBT 布局与调色板打包

- `Chunk.NBT` 保存完整根文档。存在 `Level` 复合标签时自动走旧版布局（`Sections`、`TileEntities`、`Palette`/`BlockStates`）；否则走现代布局（`sections`、`block_entities`、`block_states`/`biomes`）。写回时沿用原文档布局。
- 旧版 `BlockStates` 依据根部 `DataVersion` 选择位打包规则：小于 `2529` 时为可跨 64 位 long 的连续位流；自 `2529`（20w17a）起每个索引独占同一 long 内的位段，剩余位留空。写回保持同一规则。
- 旧版单一调色板仍写出完整索引数组；现代 `block_states` 单一调色板省略 `data`。1.13 之前的 `Blocks`/`Data`/`Add` 数字 ID 格式在读取 section 时明确报错。
- 现代调色板允许省略默认属性；若传入 `Options.LegacyJavaBlockCvt`，解码时仅补齐缺失属性而保留存档中的显式值。
- `Section.Blocks == nil` 表示缺少方块字段（如仅含光照的 section）。`Section.Biomes` 为 4×4×4（64 项）字符串数组，顺序固定为 Y-Z-X。

## 实体、原始记录与并行处理

- `World.ReadChunkEntities` 优先读取独立 `entities` region 中的实体记录，缺失时回退读取地形区块中的 `Level.Entities`。
- `World.ReadRaw` / `World.WriteRaw` 访问带时间戳的压缩 `region.Record`。工作协程可并行调用 `region.Compress`（内部通过 `sync.Pool` 复用 zlib 工作区，返回独立字节切片）、`DecodeChunk` 与 `DecodeEntities`，再交由世界句柄所有者写入。

## 持久化与快照顺序

1. `World.Flush()` 将所有缓存 region 的头表与外置删除操作刷入文件后端。
2. `World.Commit()` 先执行 `Flush`，再调用后端的 `Commit()`。
3. 使用 PackFS 时，创建快照前须先调用 `World.Flush()`；恢复快照前先关闭 `World`；关闭容器前先关闭 `World`。
