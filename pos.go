// Package celler 提供各类原生存档包共享的区块坐标与方块坐标类型。
package celler

// ChunkPos 表示一个 16×16 垂直区块柱子的坐标。
type ChunkPos struct{ X, Z int32 }

// BlockPos 表示维度内的绝对方块坐标。
type BlockPos struct{ X, Y, Z int32 }

// Chunk 返回该方块所属的区块坐标。
func (p BlockPos) Chunk() ChunkPos { return ChunkPos{X: p.X >> 4, Z: p.Z >> 4} }
