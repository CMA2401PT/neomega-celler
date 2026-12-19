# Bedrock 存档与 subchunk 指南

`celler/bedrock` 处理原生 Bedrock 世界目录中的 LevelDB 记录、多层 subchunk、生物群系、实体与 `level.dat`。

## LevelDB 键结构

- 区块前缀由 `ChunkPrefix(pos, dimension)` 生成：小端 `int32` 编码的 `X`、`Z`；`dimension == 0`（主世界）时不附加维度字段，非零维度附加 4 字节小端 `dimension`。
- `Chunk.Records` 按“前缀之后的键后缀”保存原始字节。`ParseChunkKey` 识别 `0x2b..0x41` 保留区块标签范围与 `0x76`；`TagSubChunk`（`0x2f`）额外携带 1 字节有符号 `Y`。
- 实体索引键为 `digp` + `ChunkPrefix`，内容为若干 8 字节实体 ID；每条实体正文保存在 `actorprefix` + `ID(8)` 键下，值为小端 NBT 文档。

## 区块读写与批量提交

- `World.ReadChunk` 返回独立拷贝的记录字节；`World.WriteChunk` 在单个 LevelDB batch 中原子替换该区块已识别的记录集合，其他数据库键保持原值。
- `World.ScanChunks` 基于一致的数据库快照遍历，按 `X/Z` 与维度排序交付，并提前克隆字节以保证迭代器前进后数据仍然有效。
- 并行批量导入时，工作协程调用 `EncodeChunk(chunk, actors)` 生成只读的 `*EncodedChunk`（输入随即释放），再由世界句柄所有者调用 `World.WriteChunks(records, WriteChunksOptions{})` 合并提交。`actors == nil` 保留原有实体索引，非 `nil` 空切片删除该柱 `digp` 索引。`NewWorld: true` 可跳过旧记录扫描。
- `World.ReadChunkActors` 与 `World.WriteChunkActors` 独立读写单柱实体；缺失或单条损坏的实体记录在读取时跳过，写入通过 `leveldb.Batch` 原子提交。

## Persistent、Runtime 与 Network Subchunk

- `Section` 表示持久磁盘 subchunk，支持版本 1（固定 1 层）、8（可变层数）与 9（可变层数且载荷内携带 `Y`，解码时校验与数据库键 `Y` 一致）。
- 每个调色板条目为 `bedrock.Block{State, Version}`，版本号属于条目本身，同一 section 内可混用不同版本。未改动的条目在写回时复用原 NBT 文档，保留额外字段与根名。
- `NetworkSection` 用于解码网络 subchunk（版本 8/9，调色板大小与 ID 采用有符号 ZigZag varint32，宽度 `0x7f` 表示复用上一层调色板与索引），`Remaining` 指向末尾剩余字节（如方块实体 NBT）。
- `RuntimeSection` 保存无网络尾部的运行时调色板层（`Palette[uint32]`）。`NetworkSection.ToRuntimeSection`、`RuntimeSection.ToSection`、`Section.ToRuntimeSection` 与 `NetworkSection.ToSection` 在三者之间转换，输出层均独立可编辑。

## 生物群系与世界元数据

- `Chunk.Biomes2D` / `SetBiomes2D` 对应固定 768 字节的 `TagData2D`（`256` 个小端 `int16` 高度 + `256` 字节群系 ID）。
- `Chunk.Biomes3D` / `SetBiomes3D` 对应 `TagData3D`（`256` 个 `int16` 高度 + 顺序排列的 16³ 数值调色板）。`Values == nil`（磁盘头字节 `0xff`）表示沿用上一 section，首项不可沿用。首个 section 的 Y 由维度高度定义决定。
- `World.ReadLevel` / `World.WriteLevel` 保留 `level.dat` 的 8 字节小端文件头（版本号 + NBT 长度）与小端根文档；写入通过临时文件与重命名完成并提交目录后端。

## `.mcworld` 只读访问

`celler/bedrock/mcworld.Open` 直接从 zip 打开只读 `.mcworld`，不解压到临时目录，并通过 `Bedrock()` 返回 `*bedrock.World`。`Store` 条目按原偏移随机读取，`Deflate` 条目首次打开时展开到内存缓存。关闭时先关 LevelDB，再释放 zip 文件句柄。
